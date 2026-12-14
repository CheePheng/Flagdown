package sim

import (
	"encoding/binary"
	"errors"
	"maps"
	"math"
	"math/rand/v2"
	"slices"

	"github.com/CheePheng/Flagdown/city"
)

// A snapshot is a whole World as bytes: Save writes one, Load reads it back.
// The page opens on a snapshot of a city an hour and a half into rush hour,
// made when the site is built, rather than playing that hour and a half in the
// visitor's browser first. A loaded world plays on exactly as the saved one
// would have (TestSaveLoad), so the page still shows this engine's own city.

const (
	snapMagic   = "FDSN"
	snapVersion = 1
	// startMinutes of rush hour are played before the page's city is saved:
	// by then the two ways of dispatching have settled into their usual gap,
	// which takes about an hour to open (go run ./cmd/proof -timeline).
	startMinutes = 90
)

var errSnapshot = errors.New("sim: not a snapshot of this city")

// StartCity plays the city the page opens on: seed 1, an hour and a half into
// rush hour.
func StartCity(c *city.City) *World {
	w := New(c, DefaultConfig(1))
	w.SetConditions(Conditions{Rush: true})
	for w.Now < startMinutes*60_000 {
		w.Step()
	}
	return w
}

func (c Conditions) bits() uint64 {
	var b uint64
	for i, on := range []bool{c.Rush, c.Rain, c.Jam} {
		if on {
			b |= 1 << i
		}
	}
	return b
}

type enc struct{ b []byte }

func (e *enc) u(v uint64)  { e.b = binary.AppendUvarint(e.b, v) }
func (e *enc) i(v int64)   { e.b = binary.AppendVarint(e.b, v) }
func (e *enc) f(v float64) { e.b = binary.LittleEndian.AppendUint64(e.b, math.Float64bits(v)) }
func (e *enc) t(v bool) {
	if v {
		e.u(1)
	} else {
		e.u(0)
	}
}

// path writes a path as its first edge, then for each next edge its place
// among the edges leaving the junction before it: mostly one byte an edge.
func (e *enc) path(c *city.City, p []city.Edge) {
	e.u(uint64(len(p)))
	for i, x := range p {
		if i == 0 {
			e.u(uint64(x))
			continue
		}
		k := slices.Index(c.Out(c.To(p[i-1])), x)
		if k < 0 {
			panic("sim: saving a path with a gap in it")
		}
		e.u(uint64(k))
	}
}

// dec reads what enc wrote. Bad input panics with errSnapshot, which Load
// turns into an error.
type dec struct{ b []byte }

func (d *dec) u() uint64 {
	v, n := binary.Uvarint(d.b)
	if n <= 0 {
		panic(errSnapshot)
	}
	d.b = d.b[n:]
	return v
}

func (d *dec) i() int64 {
	v, n := binary.Varint(d.b)
	if n <= 0 {
		panic(errSnapshot)
	}
	d.b = d.b[n:]
	return v
}

func (d *dec) take(n int) []byte {
	if n > len(d.b) {
		panic(errSnapshot)
	}
	v := d.b[:n]
	d.b = d.b[n:]
	return v
}

func (d *dec) f() float64 { return math.Float64frombits(binary.LittleEndian.Uint64(d.take(8))) }
func (d *dec) t() bool    { return d.n(1) == 1 }

// n reads a whole number no bigger than max.
func (d *dec) n(max int) int {
	v := d.u()
	if v > uint64(max) {
		panic(errSnapshot)
	}
	return int(v)
}

func (d *dec) path(c *city.City) []city.Edge {
	n := d.n(len(c.Segs) * 2)
	if n == 0 {
		return nil
	}
	p := make([]city.Edge, n)
	p[0] = city.Edge(d.n(len(c.Segs)*2 - 1))
	for i := 1; i < n; i++ {
		out := c.Out(c.To(p[i-1]))
		p[i] = out[d.n(len(out)-1)]
	}
	return p
}

// Save writes the world as bytes for Load.
func (w *World) Save() []byte {
	c := w.City
	e := enc{b: []byte(snapMagic)}
	e.u(snapVersion)
	e.u(uint64(len(c.Nodes)))
	e.u(uint64(len(c.Segs)))
	cfg := w.Cfg
	e.u(cfg.Seed)
	e.u(uint64(cfg.Cars))
	e.f(cfg.StartBusy)
	e.f(cfg.PerMinute)
	e.u(uint64(cfg.MaxPickup))
	e.i(cfg.Batch)
	e.i(cfg.Step)
	e.i(cfg.WarmUp)
	e.i(cfg.CountUntil)
	e.f(cfg.JB)
	e.f(cfg.Cross)
	e.i(w.Now)
	e.u(w.Cond.bits())
	e.i(w.next)
	e.i(int64(w.nextID))
	src, err := w.src.MarshalBinary()
	if err != nil {
		panic(err)
	}
	e.u(uint64(len(src)))
	e.b = append(e.b, src...)

	// Every rider the world still knows, each once, in a fixed order.
	index := map[*Rider]int{}
	var riders []*Rider
	add := func(r *Rider) {
		if _, ok := index[r]; r != nil && !ok {
			index[r] = len(riders)
			riders = append(riders, r)
		}
	}
	for _, r := range w.open {
		add(r)
	}
	for _, f := range w.Fleets {
		for _, r := range f.waiting {
			add(r)
		}
		for i := range f.Cars {
			add(f.Cars[i].rider)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(w.mine)) {
		add(w.mine[id])
	}
	e.u(uint64(len(riders)))
	for _, r := range riders {
		e.i(int64(r.ID))
		e.t(r.Mine)
		e.i(r.At)
		e.u(uint64(r.From))
		e.u(uint64(r.To))
		e.i(r.Patience)
		var trip []city.Edge
		for _, st := range r.In {
			if st.Status <= InCar { // some fleet still has the ride ahead of it
				trip = r.Trip
			}
		}
		e.path(c, trip)
		for _, st := range r.In {
			e.u(uint64(st.Status))
			e.i(int64(st.Car))
			e.i(st.AssignedAt)
			e.i(st.PickedAt)
			e.i(st.DoneAt)
			e.i(int64(st.ETA))
			e.i(st.emptyDm)
		}
	}
	e.u(uint64(len(w.open)))
	for _, r := range w.open {
		e.u(uint64(index[r]))
	}

	for _, f := range w.Fleets {
		t := &f.Total
		for _, v := range []int64{int64(t.Asked), int64(t.Picked), int64(t.Done), int64(t.GaveUp), t.WaitMs, t.EmptyDm} {
			e.i(v)
		}
		for _, h := range t.hist {
			e.i(int64(h))
		}
		e.t(f.changed)
		e.u(uint64(len(f.free)))
		for _, id := range f.free {
			e.u(uint64(id))
		}
		e.u(uint64(len(f.waiting)))
		for _, r := range f.waiting {
			e.u(uint64(index[r]))
		}
		f.recent.prune(w.Now)
		ev := f.recent.events[f.recent.head:]
		e.i(f.recent.span)
		e.u(uint64(len(ev)))
		for _, x := range ev {
			e.i(x.at)
			e.u(uint64(x.kind))
			e.i(x.waitMs)
			e.i(x.emptyDm)
		}
		for i := range f.Cars {
			car := &f.Cars[i]
			e.u(uint64(car.State))
			e.u(uint64(car.Node))
			e.u(uint64(car.idx))
			e.i(car.prog)
			e.i(car.until)
			if car.rider == nil {
				e.u(0)
			} else {
				e.u(uint64(index[car.rider]) + 1)
			}
			if car.State == ToPickup {
				e.path(c, car.path)
			}
		}
	}
	return e.b
}

// Load reads a world that Save wrote, for the same city.
func Load(c *city.City, data []byte) (w *World, err error) {
	defer func() {
		if recover() != nil {
			w, err = nil, errSnapshot
		}
	}()
	d := dec{b: data}
	if string(d.take(len(snapMagic))) != snapMagic || d.u() != snapVersion ||
		d.u() != uint64(len(c.Nodes)) || d.u() != uint64(len(c.Segs)) {
		return nil, errSnapshot
	}
	node := func() int32 { return int32(d.n(len(c.Nodes) - 1)) }

	var cfg Config
	cfg.Seed = d.u()
	cfg.Cars = d.n(1 << 20)
	cfg.StartBusy = d.f()
	cfg.PerMinute = d.f()
	cfg.MaxPickup = int32(d.n(math.MaxInt32))
	cfg.Batch = d.i()
	cfg.Step = d.i()
	cfg.WarmUp = d.i()
	cfg.CountUntil = d.i()
	cfg.JB = d.f()
	cfg.Cross = d.f()
	if cfg.Step <= 0 || cfg.Batch <= 0 {
		return nil, errSnapshot
	}
	w = &World{Cfg: cfg, City: c, router: city.NewRouter(c), demand: newDemand(c), mine: map[int32]*Rider{}}
	w.Now = d.i()
	bits := d.n(7)
	w.Cond = Conditions{Rush: bits&1 != 0, Rain: bits&2 != 0, Jam: bits&4 != 0}
	w.times = c.Times(w.Cond.traffic())
	w.next = d.i()
	w.nextID = int32(d.i())
	w.src = &rand.PCG{}
	if w.src.UnmarshalBinary(d.take(d.n(64))) != nil {
		return nil, errSnapshot
	}
	w.rng = rand.New(w.src)

	riders := make([]*Rider, d.n(len(d.b)))
	for i := range riders {
		r := &Rider{ID: int32(d.i()), Mine: d.t(), At: d.i(), From: node(), To: node(), Patience: d.i()}
		r.Trip = d.path(c)
		for k := range r.In {
			st := &r.In[k]
			st.Status = Status(d.n(int(GaveUp)))
			st.Car = int32(d.i())
			st.AssignedAt = d.i()
			st.PickedAt = d.i()
			st.DoneAt = d.i()
			st.ETA = int32(d.i())
			st.emptyDm = d.i()
		}
		riders[i] = r
		if r.Mine {
			w.mine[r.ID] = r
		}
	}
	rider := func() *Rider { return riders[d.n(len(riders)-1)] }
	w.open = make([]*Rider, d.n(len(riders)))
	for i := range w.open {
		r := rider()
		// Every open rider's search was made with the traffic of now
		// (SetConditions redoes them), so making it again gives the same.
		r.tree = make([]int32, len(c.Nodes))
		w.router.TimesTo(r.From, w.times, cfg.MaxPickup, r.tree)
		w.open[i] = r
	}

	for k := range w.Fleets {
		f := &Fleet{Strategy: Strategy(k)}
		t := &f.Total
		t.Asked, t.Picked, t.Done, t.GaveUp = int(d.i()), int(d.i()), int(d.i()), int(d.i())
		t.WaitMs, t.EmptyDm = d.i(), d.i()
		for h := range t.hist {
			t.hist[h] = int32(d.i())
		}
		f.changed = d.t()
		f.free = make([]int32, d.n(cfg.Cars))
		for i := range f.free {
			f.free[i] = int32(d.n(cfg.Cars - 1))
		}
		f.waiting = make([]*Rider, d.n(len(riders)))
		for i := range f.waiting {
			f.waiting[i] = rider()
		}
		f.recent.span = d.i()
		f.recent.events = make([]event, d.n(len(d.b)))
		for i := range f.recent.events {
			f.recent.events[i] = event{at: d.i(), kind: uint8(d.n(2)), waitMs: d.i(), emptyDm: d.i()}
		}
		f.Cars = make([]Car, cfg.Cars)
		for i := range f.Cars {
			car := &f.Cars[i]
			car.ID = int32(i)
			car.State = CarState(d.n(int(DroppingOff)))
			car.Node = node()
			car.idx = d.n(len(c.Segs) * 2)
			car.prog = d.i()
			car.until = d.i()
			if j := d.n(len(riders)); j > 0 {
				car.rider = riders[j-1]
			}
			switch car.State {
			case ToPickup:
				car.path = d.path(c)
			case Riding:
				car.path = car.rider.Trip
			}
		}
		w.Fleets[k] = f
	}
	if len(d.b) != 0 {
		return nil, errSnapshot
	}
	return w, nil
}
