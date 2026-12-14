package sim

import (
	"bytes"
	"encoding/binary"
	"flag"
	"fmt"
	"hash/fnv"
	"math"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/CheePheng/Flagdown/city"
)

var (
	testCity = city.Default()
	update   = flag.Bool("update", false, "rewrite testdata/golden.txt")
)

// digest sums up everything that happened in a world.
func digest(w *World) uint64 {
	h := fnv.New64a()
	put := func(v int64) { _ = binary.Write(h, binary.LittleEndian, v) }
	put(w.Now)
	for _, f := range w.Fleets {
		t := f.Total
		for _, v := range []int64{int64(t.Asked), int64(t.Picked), int64(t.Done), int64(t.GaveUp), t.WaitMs, t.EmptyDm} {
			put(v)
		}
		for _, c := range f.Cars {
			put(int64(c.State))
			put(int64(c.Node))
			put(int64(c.idx))
			put(c.prog)
		}
	}
	return h.Sum64()
}

// play runs a city through quiet traffic, rush hour, rain with a border jam,
// and a visitor's ride.
func play(seed uint64, minutes int64) *World {
	w := New(testCity, DefaultConfig(seed))
	for w.Now < minutes*60_000 {
		switch w.Now {
		case 4 * 60_000:
			w.SetConditions(Conditions{Rush: true})
		case 8 * 60_000:
			w.Call(testCity.At(1.3040, 103.8318))
		case 10 * 60_000:
			w.SetConditions(Conditions{Rush: true, Rain: true, Jam: true})
		case 16 * 60_000:
			w.SetConditions(Conditions{})
		}
		w.Step()
	}
	return w
}

func TestSameSeedSameCity(t *testing.T) {
	a, b := play(7, 12), play(7, 12)
	if digest(a) != digest(b) {
		t.Fatal("two runs with the same seed and clicks ended differently")
	}
	if digest(play(8, 12)) == digest(a) {
		t.Fatal("a different seed gave the same city")
	}
}

// TestGolden pins one run's outcome. CI also runs this test compiled to
// WebAssembly (GOOS=js GOARCH=wasm, under Node), which checks that the engine
// in the browser plays exactly the city the native engine plays.
func TestGolden(t *testing.T) {
	got := fmt.Sprintf("%016x", digest(play(1, 20)))
	if *update {
		if err := os.WriteFile("testdata/golden.txt", []byte(got+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile("testdata/golden.txt")
	if err != nil {
		t.Fatal(err)
	}
	if got != strings.TrimSpace(string(want)) {
		t.Fatalf("run digest %s, pinned %s: the engine plays a different city than it did (rerun with -update if that was intended)", got, strings.TrimSpace(string(want)))
	}
}

func TestInvariants(t *testing.T) {
	w := New(testCity, DefaultConfig(3))
	conds := []Conditions{{}, {Rush: true}, {Rush: true, Rain: true}, {Jam: true}, {}}
	for i := 0; w.Now < 40*60_000; i++ {
		if w.Now%(8*60_000) == 0 {
			w.SetConditions(conds[(w.Now/(8*60_000))%int64(len(conds))])
		}
		w.Step()
		if i%20 == 0 {
			check(t, w)
		}
	}
	for _, f := range w.Fleets {
		if f.Total.Picked == 0 || f.Total.GaveUp == 0 {
			t.Errorf("%v: %+v, want pickups and some riders giving up in the rain", f.Strategy, f.Total)
		}
	}
}

func check(t *testing.T, w *World) {
	t.Helper()
	for k, f := range w.Fleets {
		free := map[int32]bool{}
		for _, id := range f.free {
			if free[id] {
				t.Fatalf("%v: car %d listed free twice", f.Strategy, id)
			}
			free[id] = true
		}
		busy := map[*Rider]int32{}
		for i := range f.Cars {
			c := &f.Cars[i]
			if (c.State == Free) != free[c.ID] {
				t.Fatalf("%v: car %d is %v but listed free: %v", f.Strategy, c.ID, c.State, free[c.ID])
			}
			if c.State == Free {
				if c.rider != nil {
					t.Fatalf("%v: free car %d has a rider", f.Strategy, c.ID)
				}
				continue
			}
			if c.rider == nil {
				t.Fatalf("%v: busy car %d has no rider", f.Strategy, c.ID)
			}
			if other, dup := busy[c.rider]; dup {
				t.Fatalf("%v: cars %d and %d both have rider %d", f.Strategy, other, c.ID, c.rider.ID)
			}
			busy[c.rider] = c.ID
			st := c.rider.In[k]
			want := map[CarState]Status{ToPickup: CarComing, Boarding: InCar, Riding: InCar, DroppingOff: Arrived}[c.State]
			if st.Status != want || st.Car != c.ID {
				t.Fatalf("%v: car %d is %v, its rider is %v with car %d", f.Strategy, c.ID, c.State, st.Status, st.Car)
			}
		}
		for _, r := range f.waiting {
			if r.In[k].Status != Waiting || r.tree == nil {
				t.Fatalf("%v: rider %d in the queue is %v", f.Strategy, r.ID, r.In[k].Status)
			}
		}
		if s := f.Total; s.Picked+s.GaveUp > s.Asked || s.Done > s.Picked {
			t.Fatalf("%v: counts don't add up: %+v", f.Strategy, s)
		}
	}
}

func TestVisitorRide(t *testing.T) {
	w := New(testCity, DefaultConfig(5))
	for w.Now < 2*60_000 {
		w.Step()
	}
	r := w.Mine(w.Call(testCity.At(1.3040, 103.8318)))
	for w.Now < 40*60_000 && (r.In[0].Status != Arrived || r.In[1].Status != Arrived) {
		w.Step()
	}
	for k, st := range r.In {
		if st.Status != Arrived {
			t.Fatalf("fleet %d: the visitor's ride ended as %v", k, st.Status)
		}
		if wait := st.PickedAt - r.At; wait < 0 || wait > int64(w.Cfg.MaxPickup)+60_000 {
			t.Errorf("fleet %d: waited %d ms", k, wait)
		}
	}
}

// TestSaveLoad checks that a loaded city carries on exactly as the saved one
// would have, through a change of weather and a visitor's ride.
func TestSaveLoad(t *testing.T) {
	a := play(4, 14)
	saved := a.Save()
	b, err := Load(testCity, saved)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b.Save(), saved) {
		t.Fatal("saving a loaded city gave different bytes")
	}
	var ids [2]int32
	for i, w := range []*World{a, b} {
		for w.Now < 30*60_000 {
			switch w.Now {
			case 16 * 60_000:
				w.SetConditions(Conditions{})
			case 18 * 60_000:
				ids[i] = w.Call(testCity.At(1.4625, 103.7645))
			}
			w.Step()
		}
	}
	if digest(a) != digest(b) {
		t.Fatal("the loaded city played out differently")
	}
	if !bytes.Equal(a.Save(), b.Save()) {
		t.Fatal("the loaded city ended in a different state")
	}
	for k := range a.Fleets {
		if ra, rb := a.Recent(a.Fleets[k]), b.Recent(b.Fleets[k]); ra != rb {
			t.Fatalf("fleet %d's last ten minutes: %+v, loaded %+v", k, ra, rb)
		}
	}
	if ra, rb := a.Mine(ids[0]), b.Mine(ids[1]); ra == nil || rb == nil || ra.In != rb.In {
		t.Fatal("the visitor's ride went differently in the loaded city")
	}
	for _, bad := range [][]byte{nil, saved[:len(saved)-1], append(slices.Clone(saved), 0)} {
		if _, err := Load(testCity, bad); err == nil {
			t.Fatalf("a snapshot of %d bytes loaded, want an error", len(bad))
		}
	}
}

// TestStartCity checks the city the page opens on already shows the gap.
func TestStartCity(t *testing.T) {
	if testing.Short() {
		t.Skip("plays an hour and a half")
	}
	w := StartCity(testCity)
	a, b := w.Recent(w.Fleets[Nearest]), w.Recent(w.Fleets[Together])
	t.Logf("last ten minutes: nearest car %.0fs, together %.0fs; %d bytes saved", a.AvgWait(), b.AvgWait(), len(w.Save()))
	if b.AvgWait() > 0.85*a.AvgWait() {
		t.Errorf("together waits %.0fs against %.0fs: want the page to open on a clear gap", b.AvgWait(), a.AvgWait())
	}
}

// TestTrips checks the rides riders ask for: mostly a few kilometres, a few
// across the strait, and as many each way, so cars don't drift to one side.
func TestTrips(t *testing.T) {
	w := New(testCity, DefaultConfig(11))
	const n = 40_000
	var sum, cross, jbOrigins int64
	var flow [2][2]int64
	for range n {
		a, b := w.trip()
		d := w.straight(a, b)
		if d < shortRide || a == b {
			t.Fatalf("ride of %d dm from %d to %d", d, a, b)
		}
		sum += d
		sa, sb := testCity.Side[a], testCity.Side[b]
		flow[sa][sb]++
		if sa != sb {
			cross++
		}
		if sa == 0 {
			jbOrigins++
		}
	}
	mean := float64(sum) / n / 10_000
	share := float64(cross) / n
	t.Logf("mean %.2f km in a straight line, %.1f%% across the strait, %.1f%% start in Johor Bahru, JB to SG %d, SG to JB %d",
		mean, 100*share, 100*float64(jbOrigins)/n, flow[0][1], flow[1][0])
	if mean < 3 || mean > 9 {
		t.Errorf("mean ride %.2f km, want 3 to 9", mean)
	}
	if want := w.Cfg.Cross; math.Abs(share-want) > 0.01 {
		t.Errorf("%.1f%% of rides cross the strait, want %.0f", 100*share, 100*want)
	}
	if got, want := float64(jbOrigins)/n, w.Cfg.JB+w.Cfg.Cross/2; math.Abs(got-want) > 0.01 {
		t.Errorf("%.1f%% of rides start in Johor Bahru, want %.1f", 100*got, 100*want)
	}
	if diff := flow[0][1] - flow[1][0]; diff*diff > 9*(flow[0][1]+flow[1][0]) {
		t.Errorf("%d rides JB to SG against %d back: more than chance", flow[0][1], flow[1][0])
	}
}

func TestLn(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 1))
	for i := 0; i < 100000; i++ {
		x := 1 - rng.Float64()
		if got, want := ln(x), math.Log(x); math.Abs(got-want) > 1e-15*math.Max(1, math.Abs(want)) {
			t.Fatalf("ln(%v) = %v, want %v", x, got, want)
		}
	}
}

// BenchmarkCityMinute plays one minute of a busy city with both fleets.
func BenchmarkCityMinute(b *testing.B) {
	w := New(testCity, DefaultConfig(1))
	w.SetConditions(Conditions{Rush: true})
	for w.Now < 20*60_000 {
		w.Step()
	}
	for b.Loop() {
		for range 240 {
			w.Step()
		}
	}
}
