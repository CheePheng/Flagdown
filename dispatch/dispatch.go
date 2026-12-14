// Package dispatch is Flagdown's dispatcher as a service: cars report where
// they are, riders ask for a car, and many calls run at once. It uses the same
// road map, searches and matching as the simulation (packages city and match).
//
// Each car's state is one 64-bit word, changed only by compare-and-swap, so
// sending a car can't race with the car moving or going offline: a claim
// succeeds only if the car is still exactly as the dispatcher saw it. One
// matcher goroutine decides who gets which car; the searches it needs run
// beforehand, on a fixed pool, as requests arrive.
package dispatch

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/CheePheng/Flagdown/city"
	"github.com/CheePheng/Flagdown/match"
)

// Strategy is how waiting riders get cars.
type Strategy int

const (
	// Nearest sends each rider, in the order they asked, the nearest free car.
	Nearest Strategy = iota
	// Together pairs everyone waiting with the free cars once a round, so that
	// the total time cars spend driving to riders is as small as it can be.
	Together
)

func (s Strategy) String() string {
	if s == Together {
		return "together"
	}
	return "nearest"
}

// Config sets up a Dispatcher. Fields left at zero take the defaults shown.
type Config struct {
	Strategy   Strategy
	Cars       int           // car IDs run from 0 to Cars-1 (10,000)
	MaxPickup  time.Duration // the longest drive to a rider (10 minutes)
	Round      time.Duration // Together: the time between rounds (2 s)
	MaxRound   int           // Together: the most riders in a round, oldest first (512)
	Patience   time.Duration // how long a request waits for a car (30 s)
	MaxWaiting int           // requests in hand at once before new ones are refused (2,000)
	Searchers  int           // rider searches running at once (one per CPU)
}

func (c Config) withDefaults() Config {
	if c.Cars <= 0 {
		c.Cars = 10_000
	}
	if c.MaxPickup <= 0 {
		c.MaxPickup = 10 * time.Minute
	}
	if c.Round <= 0 {
		c.Round = 2 * time.Second
	}
	if c.MaxRound <= 0 {
		c.MaxRound = 512
	}
	if c.Patience <= 0 {
		c.Patience = 30 * time.Second
	}
	if c.MaxWaiting <= 0 {
		c.MaxWaiting = 2000
	}
	if c.Searchers <= 0 {
		c.Searchers = runtime.GOMAXPROCS(0)
	}
	return c
}

// Errors the dispatcher returns.
var (
	ErrNoSuchCar = errors.New("no such car")
	ErrNotOnTrip = errors.New("the car is not on a trip")
	ErrOffMap    = errors.New("the place is off the map")
	ErrBusy      = errors.New("too many riders waiting")
	ErrClosed    = errors.New("the dispatcher has stopped")
)

// A car's word: the junction it is at (32 bits), its trip number (30) and its
// status (2). The zero word is a car that has never reported: offline.
const (
	offline = 0
	free    = 1
	busy    = 2

	tripMask = 1<<30 - 1
)

func pack(node int32, trip uint32, status uint64) uint64 {
	return uint64(uint32(node))<<32 | uint64(trip&tripMask)<<2 | status
}

func nodeOf(w uint64) int32    { return int32(uint32(w >> 32)) }
func tripOf(w uint64) uint32   { return uint32(w>>2) & tripMask }
func statusOf(w uint64) uint64 { return w & 3 }

// Ride is a car on its way to a rider.
type Ride struct {
	Car    int32
	Pickup time.Duration // driving time from the car to the rider
	Waited time.Duration // from the request arriving to the answer
	trip   uint32
}

// A request is open until the matcher answers it or its rider leaves; whichever
// comes first wins a compare-and-swap, so a car is never sent to a rider who
// has gone, and a rider is never left without the car they were sent.
const (
	open int32 = iota
	answered
	gone
)

type request struct {
	reach  []uint64 // junction<<32 | milliseconds to the rider, sorted by junction
	at     time.Time
	state  atomic.Int32
	answer chan Ride
}

// time is the driving time from junction n to the rider, or city.Inf.
func (r *request) time(n int32) int32 {
	key := uint64(n) << 32
	if i, _ := slices.BinarySearch(r.reach, key); i < len(r.reach) && r.reach[i]>>32 == key>>32 {
		return int32(uint32(r.reach[i]))
	}
	return city.Inf
}

type searcher struct {
	router *city.Router
	dist   []int32
}

type counters struct {
	requests, assigned, gaveUp, cancelled, conflicts, rounds, roundMicros atomic.Int64
}

// Dispatcher pairs riders with cars. Its methods are safe to call from many
// goroutines at once.
type Dispatcher struct {
	cfg      Config
	city     *city.City
	times    []int32
	maxMS    int32
	cars     []atomic.Uint64
	pool     chan *searcher
	incoming chan *request
	freed    chan struct{}
	quit     chan struct{}
	done     chan struct{}
	closing  sync.Once
	waiting  atomic.Int64
	box      [4]int32 // the map's extent, with a margin: min x, min y, max x, max y
	stats    counters
}

// New starts a dispatcher on the map c, with every car offline.
func New(c *city.City, cfg Config) *Dispatcher {
	cfg = cfg.withDefaults()
	d := &Dispatcher{
		cfg:      cfg,
		city:     c,
		times:    c.Times(city.Normal),
		maxMS:    int32(cfg.MaxPickup.Milliseconds()),
		cars:     make([]atomic.Uint64, cfg.Cars),
		pool:     make(chan *searcher, cfg.Searchers),
		incoming: make(chan *request, 1024),
		freed:    make(chan struct{}, 1),
		quit:     make(chan struct{}),
		done:     make(chan struct{}),
	}
	for range cfg.Searchers {
		d.pool <- &searcher{router: city.NewRouter(c), dist: make([]int32, len(c.Nodes))}
	}
	d.box = [4]int32{c.Nodes[0].X, c.Nodes[0].Y, c.Nodes[0].X, c.Nodes[0].Y}
	for _, p := range c.Nodes {
		d.box[0], d.box[1] = min(d.box[0], p.X), min(d.box[1], p.Y)
		d.box[2], d.box[3] = max(d.box[2], p.X), max(d.box[3], p.Y)
	}
	d.box[0], d.box[1], d.box[2], d.box[3] = d.box[0]-maxOff, d.box[1]-maxOff, d.box[2]+maxOff, d.box[3]+maxOff
	go d.run()
	return d
}

// Config returns the dispatcher's settings, defaults filled in.
func (d *Dispatcher) Config() Config { return d.cfg }

// maxOff is how far from the nearest junction a reported place may be.
const maxOff = 10_000 // decimetres: 1 km

// place finds the junction for a reported position: the nearest one that ok
// accepts (any, if ok is nil), within 1 km.
func (d *Dispatcher) place(lat, lon float64, ok func(int32) bool) (int32, error) {
	if !(lat >= -90 && lat <= 90 && lon >= -180 && lon <= 180) { // also refuses NaN
		return -1, ErrOffMap
	}
	p := d.city.At(lat, lon)
	if p.X < d.box[0] || p.Y < d.box[1] || p.X > d.box[2] || p.Y > d.box[3] {
		return -1, ErrOffMap
	}
	n := d.city.Nearest(p, ok)
	if n < 0 || city.Dist2(p, d.city.Nodes[n]) > maxOff*maxOff {
		return -1, ErrOffMap
	}
	return n, nil
}

func (d *Dispatcher) car(id int32) (*atomic.Uint64, error) {
	if id < 0 || int(id) >= len(d.cars) {
		return nil, ErrNoSuchCar
	}
	return &d.cars[id], nil
}

// UpdateCar records where car id is and whether it takes riders. A car on a
// trip stays busy wherever it reports from, until FinishTrip.
func (d *Dispatcher) UpdateCar(id int32, lat, lon float64, available bool) error {
	car, err := d.car(id)
	if err != nil {
		return err
	}
	node, err := d.place(lat, lon, nil)
	if err != nil {
		return err
	}
	for {
		old := car.Load()
		next := uint64(offline)
		switch {
		case statusOf(old) == busy:
			next = busy
		case available:
			next = free
		}
		if car.CompareAndSwap(old, pack(node, tripOf(old), next)) {
			if next == free && statusOf(old) != free {
				d.signal()
			}
			return nil
		}
	}
}

// FinishTrip frees car id, at the place it reports, at the end of a trip.
func (d *Dispatcher) FinishTrip(id int32, lat, lon float64) error {
	car, err := d.car(id)
	if err != nil {
		return err
	}
	node, err := d.place(lat, lon, nil)
	if err != nil {
		return err
	}
	for {
		old := car.Load()
		if statusOf(old) != busy {
			return ErrNotOnTrip
		}
		if car.CompareAndSwap(old, pack(node, tripOf(old), free)) {
			d.signal()
			return nil
		}
	}
}

// release frees a car that was sent to a rider who could not take it, unless
// the car has finished that trip already.
func (d *Dispatcher) release(id int32, trip uint32) {
	car := &d.cars[id]
	for {
		old := car.Load()
		if statusOf(old) != busy || tripOf(old) != trip {
			return
		}
		if car.CompareAndSwap(old, pack(nodeOf(old), trip, free)) {
			d.signal()
			return
		}
	}
}

// signal tells the matcher a car has become free. Signals sent while one is
// pending merge into it.
func (d *Dispatcher) signal() {
	select {
	case d.freed <- struct{}{}:
	default:
	}
}

// RequestRide asks for a car to the place given. It returns once a car is on
// its way, or with ok false when none was found within the dispatcher's
// patience. If ctx ends first, the request is withdrawn and any car already
// sent is freed again.
func (d *Dispatcher) RequestRide(ctx context.Context, lat, lon float64) (ride Ride, ok bool, err error) {
	start := time.Now()
	d.stats.requests.Add(1)
	select {
	case <-d.quit:
		return Ride{}, false, ErrClosed
	default:
	}
	node, err := d.place(lat, lon, d.city.Kerbside)
	if err != nil {
		return Ride{}, false, err
	}
	if d.waiting.Add(1) > int64(d.cfg.MaxWaiting) {
		d.waiting.Add(-1)
		return Ride{}, false, ErrBusy
	}
	reach, err := d.search(ctx, node)
	if err != nil {
		d.waiting.Add(-1)
		d.stats.cancelled.Add(1)
		return Ride{}, false, err
	}
	r := &request{reach: reach, at: start, answer: make(chan Ride, 1)}
	select {
	case d.incoming <- r:
	case <-ctx.Done():
		d.waiting.Add(-1)
		d.stats.cancelled.Add(1)
		return Ride{}, false, ctx.Err()
	case <-d.quit:
		d.waiting.Add(-1)
		return Ride{}, false, ErrClosed
	}

	patience := time.NewTimer(d.cfg.Patience - time.Since(start))
	defer patience.Stop()
	var why error
	select {
	case ride := <-r.answer:
		return d.deliver(ctx, ride, start)
	case <-patience.C:
	case <-ctx.Done():
		why = ctx.Err()
	case <-d.quit:
		why = ErrClosed
	}
	if !r.state.CompareAndSwap(open, gone) {
		// The matcher answered at the same moment.
		return d.deliver(ctx, <-r.answer, start)
	}
	d.waiting.Add(-1)
	switch why {
	case nil:
		d.stats.gaveUp.Add(1)
		return Ride{Waited: time.Since(start)}, false, nil
	case ErrClosed:
		return Ride{}, false, ErrClosed
	default:
		d.stats.cancelled.Add(1)
		return Ride{}, false, why
	}
}

// deliver hands the rider their car, or frees it again if they have gone.
func (d *Dispatcher) deliver(ctx context.Context, ride Ride, start time.Time) (Ride, bool, error) {
	if err := ctx.Err(); err != nil {
		d.release(ride.Car, ride.trip)
		d.stats.cancelled.Add(1)
		return Ride{}, false, err
	}
	ride.Waited = time.Since(start)
	d.stats.assigned.Add(1)
	return ride, true, nil
}

// search finds how long every junction within MaxPickup takes to reach the
// rider, on one of a fixed number of searchers, so memory stays flat however
// many requests arrive.
func (d *Dispatcher) search(ctx context.Context, node int32) ([]uint64, error) {
	var s *searcher
	select {
	case s = <-d.pool:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	reached := s.router.TimesTo(node, d.times, d.maxMS, s.dist)
	reach := make([]uint64, 0, reached)
	for n, t := range s.dist {
		if t != city.Inf {
			reach = append(reach, uint64(n)<<32|uint64(uint32(t)))
		}
	}
	d.pool <- s
	return reach, nil
}

// assign sends the car c to rider r, t milliseconds away. It returns false if
// the car changed since the matcher looked (it went offline, moved or was
// taken), and true once the rider is dealt with.
func (d *Dispatcher) assign(r *request, c *freeCar, t int32) bool {
	c.taken = true
	claimed := pack(nodeOf(c.word), tripOf(c.word)+1, busy)
	if !d.cars[c.id].CompareAndSwap(c.word, claimed) {
		d.stats.conflicts.Add(1)
		return false
	}
	if !r.state.CompareAndSwap(open, answered) {
		// The rider left while the car was being claimed.
		d.release(c.id, tripOf(claimed))
		return true
	}
	d.waiting.Add(-1)
	r.answer <- Ride{Car: c.id, Pickup: time.Duration(t) * time.Millisecond, trip: tripOf(claimed)}
	return true
}

// Close stops the dispatcher. Requests still waiting return ErrClosed; cars
// can still report.
func (d *Dispatcher) Close() {
	d.closing.Do(func() { close(d.quit) })
	<-d.done
}

// Stats are the dispatcher's counters since it started.
type Stats struct {
	Strategy  string
	Requests  int64 // calls to RequestRide
	Assigned  int64 // answered with a car
	GaveUp    int64 // answered without one, after the dispatcher's patience
	Cancelled int64 // withdrawn by the caller first
	Conflicts int64 // claims that lost a race for a car, retried
	Rounds    int64 // matching rounds run (Together)
	RoundTime time.Duration
	CarsFree  int
	CarsBusy  int
	Waiting   int // requests in hand
}

// Stats counts what the dispatcher has done.
func (d *Dispatcher) Stats() Stats {
	s := Stats{
		Strategy:  d.cfg.Strategy.String(),
		Requests:  d.stats.requests.Load(),
		Assigned:  d.stats.assigned.Load(),
		GaveUp:    d.stats.gaveUp.Load(),
		Cancelled: d.stats.cancelled.Load(),
		Conflicts: d.stats.conflicts.Load(),
		Rounds:    d.stats.rounds.Load(),
		RoundTime: time.Duration(d.stats.roundMicros.Load()) * time.Microsecond,
		Waiting:   int(d.waiting.Load()),
	}
	for i := range d.cars {
		switch statusOf(d.cars[i].Load()) {
		case free:
			s.CarsFree++
		case busy:
			s.CarsBusy++
		}
	}
	return s
}

// The matcher: one goroutine owns the queue of waiting riders.

type freeCar struct {
	id    int32
	word  uint64
	taken bool
}

type matcher struct {
	d      *Dispatcher
	queue  []*request // oldest first
	free   []freeCar
	cand   []int
	cost   []int64
	leave  []int64
	pick   []int
	solver match.Solver
}

func (d *Dispatcher) run() {
	defer close(d.done)
	every := 250 * time.Millisecond // Nearest: look again for cars that moved within reach
	if d.cfg.Strategy == Together {
		every = d.cfg.Round
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	m := &matcher{d: d}
	for {
		select {
		case <-d.quit:
			return
		case r := <-d.incoming:
			first := len(m.queue)
			m.queue = append(m.queue, r)
			for more := true; more; {
				select {
				case r := <-d.incoming:
					m.queue = append(m.queue, r)
				default:
					more = false
				}
			}
			if d.cfg.Strategy == Nearest {
				// Riders already waiting found no car within reach, and none has
				// been freed since unless a signal is pending: then serve them first.
				select {
				case <-d.freed:
					first = 0
				default:
				}
				m.nearest(first)
			}
		case <-d.freed:
			if d.cfg.Strategy == Nearest {
				m.nearest(0)
			}
		case <-tick.C:
			if d.cfg.Strategy == Nearest {
				m.nearest(0)
			} else {
				m.together()
			}
		}
	}
}

// snapshot lists the free cars, in ID order.
func (m *matcher) snapshot() {
	m.free = m.free[:0]
	for id := range m.d.cars {
		if w := m.d.cars[id].Load(); statusOf(w) == free {
			m.free = append(m.free, freeCar{id: int32(id), word: w})
		}
	}
}

// prune drops riders who have been answered or have gone.
func (m *matcher) prune() {
	kept := m.queue[:0]
	for _, r := range m.queue {
		if r.state.Load() == open {
			kept = append(kept, r)
		}
	}
	clear(m.queue[len(kept):])
	m.queue = kept
}

// nearest serves waiting riders from queue[first:], in the order they asked,
// each with the nearest free car within reach.
func (m *matcher) nearest(first int) {
	m.snapshot()
	if len(m.free) > 0 {
		for _, r := range m.queue[first:] {
			if r.state.Load() != open {
				continue
			}
			for {
				best, bestT := -1, int32(city.Inf)
				for i := range m.free {
					if c := &m.free[i]; !c.taken {
						if t := r.time(nodeOf(c.word)); t < bestT {
							best, bestT = i, t
						}
					}
				}
				if best < 0 || m.d.assign(r, &m.free[best], bestT) {
					break
				}
			}
		}
	}
	m.prune()
}

// together pairs the oldest MaxRound waiting riders with the free cars at once,
// so that the total time cars spend driving to riders is smallest. Leaving a
// rider for the next round is priced to grow with their wait, so nobody is
// passed over for long. A rider whose car changed meanwhile waits for the next
// round.
func (m *matcher) together() {
	start := time.Now()
	m.prune()
	n := min(len(m.queue), m.d.cfg.MaxRound)
	if n == 0 {
		return
	}
	riders := m.queue[:n]
	m.snapshot()
	m.cand = m.cand[:0]
	for i := range m.free {
		node := nodeOf(m.free[i].word)
		for _, r := range riders {
			if r.time(node) != city.Inf {
				m.cand = append(m.cand, i)
				break
			}
		}
	}
	if k := len(m.cand); k > 0 {
		m.cost, m.leave = grow(m.cost, n*k), grow(m.leave, n)
		if cap(m.pick) < n {
			m.pick = make([]int, n)
		}
		pick := m.pick[:n]
		for i, r := range riders {
			for j, c := range m.cand {
				if t := r.time(nodeOf(m.free[c].word)); t == city.Inf {
					m.cost[i*k+j] = match.Forbidden
				} else {
					m.cost[i*k+j] = int64(t)
				}
			}
			m.leave[i] = int64(m.d.maxMS) + 1 + 2*start.Sub(r.at).Milliseconds()
		}
		m.solver.Pair(n, k, m.cost, m.leave, pick)
		for i, j := range pick {
			if j >= 0 && m.cost[i*k+j] < match.Forbidden {
				m.d.assign(riders[i], &m.free[m.cand[j]], int32(m.cost[i*k+j]))
			}
		}
	}
	m.prune()
	m.d.stats.rounds.Add(1)
	m.d.stats.roundMicros.Add(time.Since(start).Microseconds())
}

func grow(s []int64, n int) []int64 {
	if cap(s) < n {
		return make([]int64, n)
	}
	return s[:n]
}
