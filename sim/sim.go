// Package sim runs two ride-hailing fleets side by side on the same city with
// the same riders. One sends the nearest free car the moment someone asks; the
// other gathers requests for two seconds, then pairs every waiting rider with
// a free car at once, so the whole street gets its cars sooner.
//
// Time is whole milliseconds, distance whole decimetres, and the random
// source is seeded, so a run with the same seed and the same clicks plays out
// identically on every machine: in a browser as WebAssembly or on a CI server.
package sim

import (
	"math/rand/v2"
	"slices"

	"github.com/CheePheng/Flagdown/city"
	"github.com/CheePheng/Flagdown/match"
)

// Strategy is how a fleet decides which car goes to which rider.
type Strategy uint8

const (
	// Nearest sends the nearest free car as soon as a rider asks, first come, first served.
	Nearest Strategy = iota
	// Together waits for the next round (every Config.Batch) and pairs all
	// waiting riders with free cars so the total time to reach them is smallest.
	Together
)

func (s Strategy) String() string {
	if s == Nearest {
		return "nearest"
	}
	return "together"
}

// Config sets up a city.
type Config struct {
	Seed       uint64
	Cars       int     // cars in each fleet
	StartBusy  float64 // share of cars that start part-way through a ride
	PerMinute  float64 // riders asking per minute when nothing unusual is happening
	MaxPickup  int32   // the farthest a car is sent, in milliseconds of driving
	Batch      int64   // milliseconds between "match together" rounds
	Step       int64   // milliseconds of city time per step
	WarmUp     int64   // riders asking before this don't count in Fleet.Total
	CountUntil int64   // riders asking at or after this don't count either (0: no end)
	JB         float64 // share of rides within Johor Bahru
	Cross      float64 // share of rides across the strait, half each way (the rest are within Singapore)
}

// counts says whether a rider who asked at time at belongs in Fleet.Total.
func (c *Config) counts(at int64) bool {
	return at >= c.WarmUp && (c.CountUntil == 0 || at < c.CountUntil)
}

// DefaultConfig is the city on the page.
func DefaultConfig(seed uint64) Config {
	return Config{Seed: seed, Cars: 600, StartBusy: 0.75, PerMinute: 28, MaxPickup: 10 * 60_000, Batch: 2000, Step: 250, JB: 0.2, Cross: 0.05}
}

// Conditions are what is happening in the city.
type Conditions struct {
	Rush bool // more riders, slower roads
	Rain bool // more riders, much slower roads
	Jam  bool // the Causeway and the Second Link crawl
}

func (c Conditions) demand() float64 {
	m := 1.0
	if c.Rush {
		m *= 1.2
	}
	if c.Rain {
		m *= 1.1
	}
	return m
}

func (c Conditions) traffic() city.Traffic {
	t := city.Normal
	if c.Rush {
		t.All = t.All * 88 / 100
	}
	if c.Rain {
		t.All = t.All * 85 / 100
	}
	if c.Jam {
		t.Border = 10
	}
	return t
}

const (
	boardMs = 30_000 // a rider getting in
	dropMs  = 20_000 // a rider getting out
)

// Status is where a rider is, in one fleet.
type Status uint8

const (
	Waiting   Status = iota // asked, no car yet
	CarComing               // a car is on its way
	InCar                   // picked up
	Arrived                 // dropped at the destination
	GaveUp                  // no car came in time
)

// RiderState is what happened to a rider in one fleet.
type RiderState struct {
	Status     Status
	Car        int32
	AssignedAt int64
	PickedAt   int64
	DoneAt     int64
	ETA        int32 // the pickup time promised when the car was sent, in ms
	emptyDm    int64
}

// Rider is someone asking for a ride. Both fleets see the same riders.
type Rider struct {
	ID       int32
	Mine     bool // asked by the visitor
	At       int64
	From, To int32
	Patience int64
	Trip     []city.Edge
	In       [2]RiderState
	tree     []int32 // driving time from every junction to the pickup, while some fleet still needs it
}

// World is the city with its two fleets.
type World struct {
	Cfg    Config
	City   *city.City
	Now    int64
	Cond   Conditions
	Fleets [2]*Fleet

	router *city.Router
	times  []int32
	src    *rand.PCG // rng's state, kept for Save
	rng    *rand.Rand
	next   int64
	nextID int32
	open   []*Rider
	pool   [][]int32
	demand demand
	mine   map[int32]*Rider
}

// New sets up a city. Cars start at the same junctions in both fleets.
func New(c *city.City, cfg Config) *World {
	w := &World{
		Cfg:    cfg,
		City:   c,
		router: city.NewRouter(c),
		src:    rand.NewPCG(cfg.Seed, 0x9e3779b97f4a7c15),
		demand: newDemand(c),
		mine:   map[int32]*Rider{},
	}
	w.rng = rand.New(w.src)
	w.times = c.Times(w.Cond.traffic())
	// Most cars start part-way through a ride, as if the city had been
	// running for a while: from empty it takes an hour of city time to fill
	// up. A long ride is more likely to be under way at any moment than a
	// short one, so rides are kept in proportion to their length.
	starts := make([]Car, cfg.Cars)
	for i := range starts {
		car := &starts[i]
		car.ID = int32(i)
		if w.rng.Float64() >= cfg.StartBusy {
			_, car.Node = w.trip() // free, where its last ride ended
			continue
		}
		var from, to int32
		for {
			from, to = w.trip()
			if w.rng.Int64N(longRide) < min(w.straight(from, to), longRide) {
				break
			}
		}
		r := &Rider{ID: -1, At: -1, From: from, To: to}
		trip, t := w.router.Route(from, to, w.times)
		r.Trip = trip
		r.In[0] = RiderState{Status: InCar, Car: car.ID}
		r.In[1] = r.In[0]
		car.State, car.Node, car.rider, car.path = Riding, from, r, trip
		w.drive(car, w.rng.Int64N(int64(t)))
	}
	for k := range w.Fleets {
		w.Fleets[k] = newFleet(Strategy(k), starts)
	}
	w.next = w.gap()
	return w
}

// Times returns how long each road piece takes to drive right now, in ms.
func (w *World) Times() []int32 { return w.times }

func (w *World) gap() int64 {
	return 1 + int64(expo(w.rng)*60000/(w.Cfg.PerMinute*w.Cond.demand()))
}

// SetConditions changes what is happening in the city.
func (w *World) SetConditions(c Conditions) {
	if c == w.Cond {
		return
	}
	rate := c.demand() != w.Cond.demand()
	w.Cond = c
	w.times = w.City.Times(c.traffic())
	for _, r := range w.open {
		w.router.TimesTo(r.From, w.times, w.Cfg.MaxPickup, r.tree)
	}
	for _, f := range w.Fleets {
		f.changed = true
	}
	if rate {
		// Arrivals have no memory, so the next one can be drawn afresh at the new rate.
		w.next = w.Now + w.gap()
	}
}

// Step moves the city on by Config.Step.
func (w *World) Step() {
	w.Now += w.Cfg.Step
	for w.next <= w.Now {
		from, to := w.trip()
		w.addRider(from, to, w.next, false)
		w.next += w.gap()
	}
	for _, f := range w.Fleets {
		w.move(f)
		w.expire(f)
		if f.Strategy == Nearest {
			w.matchNearest(f)
		} else if w.Now%w.Cfg.Batch == 0 {
			w.matchTogether(f)
		}
	}
	kept := w.open[:0]
	for _, r := range w.open {
		if r.In[0].Status == Waiting || r.In[1].Status == Waiting {
			kept = append(kept, r)
			continue
		}
		w.pool = append(w.pool, r.tree)
		r.tree = nil
	}
	clear(w.open[len(kept):])
	w.open = kept
}

// Call adds the visitor's own ride at the street corner nearest to p and
// returns its ID.
func (w *World) Call(p city.Point) int32 {
	from := w.City.Nearest(p, func(n int32) bool { return pickupOK(w.City, n) })
	r := w.addRider(from, w.destination(from), w.Now, true)
	w.mine[r.ID] = r
	return r.ID
}

// Mine returns the visitor's ride with the given ID, or nil.
func (w *World) Mine(id int32) *Rider { return w.mine[id] }

func (w *World) addRider(from, to int32, at int64, mine bool) *Rider {
	r := &Rider{ID: w.nextID, Mine: mine, At: at, From: from, To: to}
	w.nextID++
	r.Patience = 120_000 + w.rng.Int64N(120_001)
	if mine {
		r.Patience = 300_000
	}
	r.Trip, _ = w.router.Route(from, r.To, w.times)
	if n := len(w.pool); n > 0 {
		r.tree = w.pool[n-1]
		w.pool = w.pool[:n-1]
	} else {
		r.tree = make([]int32, len(w.City.Nodes))
	}
	w.router.TimesTo(from, w.times, w.Cfg.MaxPickup, r.tree)
	w.open = append(w.open, r)
	for _, f := range w.Fleets {
		f.waiting = append(f.waiting, r)
		f.changed = true
		if w.Cfg.counts(at) {
			f.Total.Asked++
		}
		f.recent.add(event{at: at, kind: 0})
	}
	return r
}

// Rides, in straight-line decimetres.
const (
	shortRide = 15_000  // anything shorter, people walk
	rideScale = 40_000  // each further 4 km makes a ride about a third as likely (8 km across the strait)
	longRide  = 200_000 // for picking rides already under way at the start
)

// trip picks where a ride starts and ends. First whether it stays in Johor
// Bahru, stays in Singapore or crosses; then both ends are drawn from the
// busy places and the pair is kept or thrown back by how far apart they are.
// A ride from A to B is exactly as likely as one from B to A, so cars end up
// where the next riders are rather than slowly piling up somewhere quiet.
func (w *World) trip() (from, to int32) {
	u := w.rng.Float64()
	sa, sb := uint8(1), uint8(1)
	switch {
	case u < w.Cfg.Cross:
		sa, sb = 0, 1
	case u < w.Cfg.Cross+w.Cfg.JB:
		sa, sb = 0, 0
	}
	for {
		from, to = w.demand.pick(w.rng, sa), w.demand.pick(w.rng, sb)
		if w.keep(from, to) {
			break
		}
	}
	if sa != sb && w.rng.IntN(2) == 0 {
		from, to = to, from
	}
	return from, to
}

// destination picks where someone asking at from is going, by the same rule.
func (w *World) destination(from int32) int32 {
	side := w.City.Side[from]
	if w.rng.Float64() < w.Cfg.Cross {
		side = 1 - side
	}
	for range 100_000 {
		if to := w.demand.pick(w.rng, side); w.keep(from, to) {
			return to
		}
	}
	for { // a far corner of the map: any ride will do
		if to := w.demand.pick(w.rng, side); w.straight(from, to) >= shortRide {
			return to
		}
	}
}

// keep draws whether to keep a ride from a to b: the further apart, the less
// likely.
func (w *World) keep(a, b int32) bool {
	d := w.straight(a, b)
	if d < shortRide {
		return false
	}
	scale := float64(rideScale)
	if w.City.Side[a] != w.City.Side[b] {
		scale *= 2
	}
	return int64(expo(w.rng)*scale) > d-shortRide
}

// straight is the straight-line distance between two junctions in decimetres.
func (w *World) straight(a, b int32) int64 {
	return int64(city.Dist(w.City.Nodes[a], w.City.Nodes[b]))
}

// Recent sums up a fleet's last ten minutes of city time.
func (w *World) Recent(f *Fleet) Stats { return f.recent.sum(w.Now) }

// Car is one car in a fleet.
type Car struct {
	ID    int32
	State CarState
	Node  int32 // where it waits while free
	path  []city.Edge
	idx   int
	prog  int64 // progress along path[idx], out of full
	until int64
	rider *Rider
}

// CarState is what a car is doing.
type CarState uint8

const (
	Free CarState = iota
	ToPickup
	Boarding
	Riding
	DroppingOff
)

const full = 1 << 20

// Where returns the edge a car is on and how far along it is, in decimetres;
// e is -1 when the car is standing at its junction.
func (car *Car) Where(c *city.City) (e city.Edge, pos int32) {
	if (car.State == ToPickup || car.State == Riding) && car.idx < len(car.path) {
		e := car.path[car.idx]
		return e, int32(car.prog * int64(c.Seg(e).Length) / full)
	}
	return -1, 0
}

// Rider returns the rider a car is busy with, or nil.
func (car *Car) Rider() *Rider { return car.rider }

// PathLeft returns the edges the car still has to drive, current one first.
func (car *Car) PathLeft() []city.Edge {
	if car.idx < len(car.path) {
		return car.path[car.idx:]
	}
	return nil
}

// Fleet is one way of running the same cars.
type Fleet struct {
	Strategy Strategy
	Cars     []Car
	Total    Stats // riders who asked after the warm-up

	free    []int32
	waiting []*Rider
	changed bool
	recent  window
	solver  match.Solver
	cand    []int32
	cost    []int64
	leave   []int64
	pick    []int
}

func newFleet(s Strategy, starts []Car) *Fleet {
	f := &Fleet{Strategy: s, Cars: slices.Clone(starts), recent: window{span: 10 * 60_000}}
	for _, car := range f.Cars {
		if car.State == Free {
			f.free = append(f.free, car.ID)
		}
	}
	return f
}

// Waiting returns the riders still waiting for a car, oldest first.
func (f *Fleet) Waiting() []*Rider { return f.waiting }

// FreeCars returns how many cars are free.
func (f *Fleet) FreeCars() int { return len(f.free) }

// drive moves a car along its path for dt ms and reports whether it got to
// the end, and how much of dt was left over when it did.
func (w *World) drive(car *Car, dt int64) (left int64, arrived bool) {
	for dt > 0 && car.idx < len(car.path) {
		t := int64(w.times[car.path[car.idx]>>1])
		need := (full - car.prog) * t / full
		if need <= dt {
			dt -= need
			car.idx++
			car.prog = 0
			continue
		}
		car.prog += dt * full / t
		dt = 0
	}
	return dt, car.idx >= len(car.path)
}

func (w *World) move(f *Fleet) {
	k := f.Strategy
	for i := range f.Cars {
		car := &f.Cars[i]
		switch car.State {
		case ToPickup:
			if left, ok := w.drive(car, w.Cfg.Step); ok {
				r := car.rider
				st := &r.In[k]
				st.Status, st.PickedAt = InCar, w.Now-left
				wait := st.PickedAt - r.At
				if w.Cfg.counts(r.At) {
					f.Total.picked(wait, st.emptyDm)
				}
				f.recent.add(event{at: st.PickedAt, kind: 1, waitMs: wait, emptyDm: st.emptyDm})
				car.State, car.until, car.Node = Boarding, st.PickedAt+boardMs, r.From
			}
		case Boarding:
			if w.Now >= car.until {
				car.State, car.path, car.idx, car.prog = Riding, car.rider.Trip, 0, 0
			}
		case Riding:
			if left, ok := w.drive(car, w.Cfg.Step); ok {
				r := car.rider
				st := &r.In[k]
				st.Status, st.DoneAt = Arrived, w.Now-left
				if w.Cfg.counts(r.At) {
					f.Total.Done++
				}
				car.State, car.until, car.Node = DroppingOff, st.DoneAt+dropMs, r.To
			}
		case DroppingOff:
			if w.Now >= car.until {
				car.State, car.rider, car.path = Free, nil, nil
				f.free = append(f.free, car.ID)
				f.changed = true
			}
		}
	}
}

func (w *World) expire(f *Fleet) {
	kept := f.waiting[:0]
	for _, r := range f.waiting {
		if w.Now-r.At >= r.Patience {
			st := &r.In[f.Strategy]
			st.Status, st.DoneAt = GaveUp, w.Now
			if w.Cfg.counts(r.At) {
				f.Total.GaveUp++
			}
			f.recent.add(event{at: w.Now, kind: 2})
			continue
		}
		kept = append(kept, r)
	}
	clear(f.waiting[len(kept):])
	f.waiting = kept
}

// matchNearest serves riders in the order they asked, each with the nearest
// free car that can reach them in time.
func (w *World) matchNearest(f *Fleet) {
	if !f.changed {
		return
	}
	f.changed = false
	kept := f.waiting[:0]
	for _, r := range f.waiting {
		best, bestT := int32(-1), int32(city.Inf)
		for _, id := range f.free {
			if t := r.tree[f.Cars[id].Node]; t < bestT || (t == bestT && t != city.Inf && id < best) {
				best, bestT = id, t
			}
		}
		if best >= 0 {
			w.assign(f, r, best, bestT)
			continue
		}
		kept = append(kept, r)
	}
	clear(f.waiting[len(kept):])
	f.waiting = kept
}

// matchTogether pairs every waiting rider with a free car at once, so the
// total time cars spend reaching riders is smallest. Riders who have waited
// longer count for more, so nobody is passed over for long.
func (w *World) matchTogether(f *Fleet) {
	n := len(f.waiting)
	if n == 0 || len(f.free) == 0 {
		return
	}
	f.cand = f.cand[:0]
	for _, id := range f.free {
		node := f.Cars[id].Node
		for _, r := range f.waiting {
			if r.tree[node] != city.Inf {
				f.cand = append(f.cand, id)
				break
			}
		}
	}
	m := len(f.cand)
	if m == 0 {
		return
	}
	f.cost = grow(f.cost, n*m)
	f.leave = grow(f.leave, n)
	if cap(f.pick) < n {
		f.pick = make([]int, n)
	}
	pick := f.pick[:n]
	for i, r := range f.waiting {
		for j, id := range f.cand {
			if t := r.tree[f.Cars[id].Node]; t == city.Inf {
				f.cost[i*m+j] = match.Forbidden
			} else {
				f.cost[i*m+j] = int64(t)
			}
		}
		f.leave[i] = int64(w.Cfg.MaxPickup) + 1 + 2*(w.Now-r.At)
	}
	f.solver.Pair(n, m, f.cost[:n*m], f.leave[:n], pick)
	kept := f.waiting[:0]
	for i, r := range f.waiting {
		if j := pick[i]; j >= 0 {
			id := f.cand[j]
			w.assign(f, r, id, r.tree[f.Cars[id].Node])
			continue
		}
		kept = append(kept, r)
	}
	clear(f.waiting[len(kept):])
	f.waiting = kept
}

func grow(s []int64, n int) []int64 {
	if cap(s) < n {
		return make([]int64, n)
	}
	return s[:n]
}

func (w *World) assign(f *Fleet, r *Rider, id int32, eta int32) {
	car := &f.Cars[id]
	path, ok := w.City.PathTo(car.Node, r.tree, w.times)
	if !ok {
		panic("sim: a rider's search is out of date")
	}
	car.State, car.path, car.idx, car.prog, car.rider = ToPickup, path, 0, 0, r
	for i, x := range f.free {
		if x == id {
			f.free[i] = f.free[len(f.free)-1]
			f.free = f.free[:len(f.free)-1]
			break
		}
	}
	st := &r.In[f.Strategy]
	st.Status, st.Car, st.AssignedAt, st.ETA = CarComing, id, w.Now, eta
	st.emptyDm = w.City.PathLength(path)
}
