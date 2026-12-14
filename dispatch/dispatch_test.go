package dispatch

import (
	"context"
	"errors"
	"math"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CheePheng/Flagdown/city"
)

var (
	testCity  = city.Default()
	testTimes = testCity.Times(city.Normal)
	// A street in the middle of Johor Bahru.
	centre = testCity.Nearest(testCity.At(1.4627, 103.7647), testCity.Kerbside)
)

func latLon(n int32) (float64, float64) { return testCity.LatLon(testCity.Nodes[n]) }

// timesTo returns the driving time from every junction to n, up to limit.
func timesTo(n int32, limit time.Duration) []int32 {
	dist := make([]int32, len(testCity.Nodes))
	city.NewRouter(testCity).TimesTo(n, testTimes, int32(limit.Milliseconds()), dist)
	return dist
}

// placeable says whether a position reported at junction n is placed back at
// n, for a rider (who must stand at the kerb) or a car.
func placeable(n int32, rider bool) bool {
	var ok func(int32) bool
	if rider {
		if !testCity.Kerbside(n) {
			return false
		}
		ok = testCity.Kerbside
	}
	return testCity.Nearest(testCity.At(latLon(n)), ok) == n
}

// area lists the kerbside junctions within limit of centre.
func area(limit time.Duration) []int32 {
	var nodes []int32
	for n, t := range timesTo(centre, limit) {
		if t != city.Inf && placeable(int32(n), true) {
			nodes = append(nodes, int32(n))
		}
	}
	return nodes
}

func put(t *testing.T, d *Dispatcher, car, n int32) {
	t.Helper()
	lat, lon := latLon(n)
	if err := d.UpdateCar(car, lat, lon, true); err != nil {
		t.Fatalf("car %d at junction %d: %v", car, n, err)
	}
}

func ask(ctx context.Context, d *Dispatcher, n int32) (Ride, bool, error) {
	lat, lon := latLon(n)
	return d.RequestRide(ctx, lat, lon)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// twoRiders finds the case that tells the strategies apart: riders a and b,
// car x between them and car y just behind a. x is nearer a, so sending each
// rider the nearest car in turn gives a car x and leaves b the long drive from
// y; pairing them together gives a car y and b car x, for less driving in all.
func twoRiders(t *testing.T) (a, b, x, y int32, dA, dB []int32) {
	const margin = 5000 // ms, so that no choice is a near tie
	rng := rand.New(rand.NewPCG(7, 7))
	nodes := area(8 * time.Minute)
	for range 200 {
		a = nodes[rng.IntN(len(nodes))]
		dA = timesTo(a, 10*time.Minute)
		b = -1
		for _, n := range nodes {
			if dA[n] >= 120_000 && dA[n] <= 240_000 {
				b = n
				break
			}
		}
		if b < 0 {
			continue
		}
		dB = timesTo(b, 10*time.Minute)
		x = -1
		for n := range dA {
			n := int32(n)
			if n != a && n != b && dA[n] != city.Inf && dB[n] != city.Inf &&
				(x < 0 || max(dA[n], dB[n]) < max(dA[x], dB[x])) && placeable(n, false) {
				x = n
			}
		}
		if x < 0 {
			continue
		}
		for n := range dA {
			n := int32(n)
			if n != a && n != b && n != x && dA[n] != city.Inf && dB[n] != city.Inf &&
				dA[n] > dA[x]+margin && dA[n]+dB[x]+margin < dA[x]+dB[n] && placeable(n, false) {
				return a, b, x, n, dA, dB
			}
		}
	}
	t.Fatal("no two riders found that tell the strategies apart")
	return
}

func TestStrategies(t *testing.T) {
	a, b, x, y, dA, dB := twoRiders(t)
	ms := func(n int32) time.Duration { return time.Duration(n) * time.Millisecond }
	t.Logf("car x: %v to rider a, %v to b; car y: %v to a, %v to b", ms(dA[x]), ms(dB[x]), ms(dA[y]), ms(dB[y]))
	ctx := context.Background()

	t.Run("nearest", func(t *testing.T) {
		d := New(testCity, Config{Strategy: Nearest, Cars: 2})
		defer d.Close()
		put(t, d, 0, x)
		put(t, d, 1, y)
		first, ok, err := ask(ctx, d, a)
		if !ok || err != nil || first.Car != 0 || first.Pickup != ms(dA[x]) {
			t.Fatalf("rider a got %+v, %v, %v; want car x, %v away", first, ok, err, ms(dA[x]))
		}
		second, ok, err := ask(ctx, d, b)
		if !ok || err != nil || second.Car != 1 || second.Pickup != ms(dB[y]) {
			t.Fatalf("rider b got %+v, %v, %v; want car y, %v away", second, ok, err, ms(dB[y]))
		}
	})

	t.Run("together", func(t *testing.T) {
		// Both requests arrive well before the first round.
		d := New(testCity, Config{Strategy: Together, Cars: 2, Round: 2 * time.Second})
		defer d.Close()
		put(t, d, 0, x)
		put(t, d, 1, y)
		var rides [2]Ride
		var wg sync.WaitGroup
		for i, n := range []int32{a, b} {
			wg.Go(func() {
				ride, ok, err := ask(ctx, d, n)
				if !ok || err != nil {
					t.Errorf("rider %d got no car: %v", i, err)
				}
				rides[i] = ride
			})
		}
		wg.Wait()
		if rides[0].Car != 1 || rides[0].Pickup != ms(dA[y]) || rides[1].Car != 0 || rides[1].Pickup != ms(dB[x]) {
			t.Fatalf("riders got %+v and %+v; want a car y and b car x", rides[0], rides[1])
		}
		if s := d.Stats(); s.Rounds != 1 {
			t.Errorf("%d rounds, want 1", s.Rounds)
		}
	})
}

// TestNoCarTwice runs riders, finished trips, withdrawn requests and cars on
// the move all at once, and checks that no car is ever sent to two riders at
// the same time. CI runs it with the race detector.
func TestNoCarTwice(t *testing.T) {
	nodes := area(4 * time.Minute)
	if len(nodes) < 100 {
		t.Fatalf("only %d junctions near the centre", len(nodes))
	}
	somewhere := func() (float64, float64) { return latLon(nodes[rand.IntN(len(nodes))]) }

	for _, strategy := range []Strategy{Nearest, Together} {
		t.Run(strategy.String(), func(t *testing.T) {
			const cars, riders = 40, 400
			d := New(testCity, Config{Strategy: strategy, Cars: cars, Round: 100 * time.Millisecond, Patience: 3 * time.Second})
			defer d.Close()
			for id := range int32(cars) {
				lat, lon := somewhere()
				if err := d.UpdateCar(id, lat, lon, true); err != nil {
					t.Fatal(err)
				}
			}

			var mu sync.Mutex
			held := make([]bool, cars)
			var got, withdrawn atomic.Int64

			stop := make(chan struct{})
			var movers sync.WaitGroup
			for range 4 {
				movers.Go(func() {
					for {
						select {
						case <-stop:
							return
						default:
						}
						lat, lon := somewhere()
						if err := d.UpdateCar(int32(rand.IntN(cars)), lat, lon, rand.IntN(10) > 0); err != nil {
							t.Error(err)
						}
						time.Sleep(time.Millisecond)
					}
				})
			}

			var wg sync.WaitGroup
			for i := range riders {
				wg.Go(func() {
					time.Sleep(time.Duration(i) * 2500 * time.Microsecond)
					ctx := context.Background()
					if i%10 == 0 { // one rider in ten gives up early
						var cancel context.CancelFunc
						ctx, cancel = context.WithTimeout(ctx, time.Duration(1+rand.IntN(200))*time.Millisecond)
						defer cancel()
					}
					lat, lon := somewhere()
					ride, ok, err := d.RequestRide(ctx, lat, lon)
					if err != nil {
						if ctx.Err() == nil {
							t.Errorf("rider %d: %v", i, err)
						}
						withdrawn.Add(1)
						return
					}
					if !ok {
						return
					}
					got.Add(1)
					mu.Lock()
					if held[ride.Car] {
						t.Errorf("car %d sent to a second rider", ride.Car)
					}
					held[ride.Car] = true
					mu.Unlock()

					time.Sleep(time.Duration(50+rand.IntN(100)) * time.Millisecond) // the trip

					mu.Lock()
					held[ride.Car] = false
					mu.Unlock()
					lat, lon = somewhere()
					if err := d.FinishTrip(ride.Car, lat, lon); err != nil {
						t.Errorf("car %d finishing its trip: %v", ride.Car, err)
					}
				})
			}
			wg.Wait()
			close(stop)
			movers.Wait()

			s := d.Stats()
			t.Logf("%d rides, %d withdrawn, %d conflicts, %d rounds", got.Load(), withdrawn.Load(), s.Conflicts, s.Rounds)
			if s.Requests != riders || s.Assigned != got.Load() || s.Cancelled != withdrawn.Load() ||
				s.Assigned+s.GaveUp+s.Cancelled != s.Requests {
				t.Errorf("stats don't add up: %+v; %d rides and %d withdrawn seen", s, got.Load(), withdrawn.Load())
			}
			if s.Waiting != 0 || s.CarsBusy != 0 {
				t.Errorf("%d still waiting and %d cars still busy", s.Waiting, s.CarsBusy)
			}
			if got.Load() < riders/2 {
				t.Errorf("only %d of %d riders got a car", got.Load(), riders)
			}
		})
	}
}

func TestWithdrawnRequestTakesNoCar(t *testing.T) {
	d := New(testCity, Config{Cars: 1})
	defer d.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, ok, err := ask(ctx, d, centre); ok || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v, %v; want the deadline", ok, err)
	}
	put(t, d, 0, centre)
	time.Sleep(400 * time.Millisecond) // the matcher looks again every 250 ms
	if s := d.Stats(); s.CarsFree != 1 || s.Waiting != 0 || s.Cancelled != 1 {
		t.Fatalf("stats %+v; want the car free and the request cancelled", s)
	}
}

func TestCarFreedForGoneRider(t *testing.T) {
	// The matcher answered a rider whose call ended at the same moment.
	d := New(testCity, Config{Cars: 1})
	defer d.Close()
	d.cars[0].Store(pack(centre, 4, busy))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, ok, err := d.deliver(ctx, Ride{Car: 0, trip: 4}, time.Now()); ok || !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, %v; want the call's own error", ok, err)
	}
	if w := d.cars[0].Load(); statusOf(w) != free || nodeOf(w) != centre {
		t.Fatalf("car left %d at %d; want free where it was", statusOf(w), nodeOf(w))
	}
	// A late release for a trip the car has already moved past does nothing.
	d.cars[0].Store(pack(centre, 5, busy))
	d.release(0, 4)
	if statusOf(d.cars[0].Load()) != busy {
		t.Fatal("a stale release freed a car on its next trip")
	}
}

func TestPatience(t *testing.T) {
	d := New(testCity, Config{Cars: 1, Patience: 200 * time.Millisecond})
	defer d.Close()
	ride, ok, err := ask(context.Background(), d, centre)
	if ok || err != nil || ride.Waited < 200*time.Millisecond {
		t.Fatalf("got %+v, %v, %v; want no car after 200 ms", ride, ok, err)
	}
	if s := d.Stats(); s.GaveUp != 1 || s.Waiting != 0 {
		t.Fatalf("stats %+v", s)
	}
}

func TestCarOnTrip(t *testing.T) {
	d := New(testCity, Config{Cars: 1})
	defer d.Close()
	put(t, d, 0, centre)
	if err := d.FinishTrip(0, 1.4627, 103.7647); !errors.Is(err, ErrNotOnTrip) {
		t.Fatalf("finishing without a trip: %v", err)
	}
	ride, ok, err := ask(context.Background(), d, centre)
	if !ok || err != nil || ride.Car != 0 || ride.Pickup != 0 {
		t.Fatalf("got %+v, %v, %v", ride, ok, err)
	}
	// Reporting from elsewhere, or as unavailable, doesn't end the trip.
	put(t, d, 0, area(time.Minute)[0])
	lat, lon := latLon(centre)
	if err := d.UpdateCar(0, lat, lon, false); err != nil {
		t.Fatal(err)
	}
	if s := d.Stats(); s.CarsBusy != 1 {
		t.Fatalf("%d cars busy, want 1", s.CarsBusy)
	}
	if err := d.FinishTrip(0, lat, lon); err != nil {
		t.Fatal(err)
	}
	if s := d.Stats(); s.CarsFree != 1 {
		t.Fatalf("%d cars free, want 1", s.CarsFree)
	}
	if err := d.FinishTrip(0, lat, lon); !errors.Is(err, ErrNotOnTrip) {
		t.Fatalf("finishing twice: %v", err)
	}
}

func TestRefuses(t *testing.T) {
	d := New(testCity, Config{Cars: 1})
	defer d.Close()
	for _, id := range []int32{-1, 1, math.MaxInt32} {
		if err := d.UpdateCar(id, 1.4627, 103.7647, true); !errors.Is(err, ErrNoSuchCar) {
			t.Errorf("car %d: %v", id, err)
		}
	}

	// A place inside the map's extent but over 1 km from any road.
	var sea [2]float64
	for x := d.box[0]; x <= d.box[2] && sea == [2]float64{}; x += 5000 {
		for y := d.box[1]; y <= d.box[3]; y += 5000 {
			p := city.Point{X: x, Y: y}
			if city.Dist2(p, testCity.Nodes[testCity.Nearest(p, nil)]) > 15_000*15_000 {
				sea[0], sea[1] = testCity.LatLon(p)
				break
			}
		}
	}
	if sea == [2]float64{} {
		t.Fatal("no place far from the roads found")
	}

	for _, p := range [][2]float64{{math.NaN(), 103.7}, {1.46, math.Inf(1)}, {91, 103.7}, {0, 0}, {1.46, 110}, sea} {
		if err := d.UpdateCar(0, p[0], p[1], true); !errors.Is(err, ErrOffMap) {
			t.Errorf("car at %v: %v", p, err)
		}
		if _, _, err := d.RequestRide(context.Background(), p[0], p[1]); !errors.Is(err, ErrOffMap) {
			t.Errorf("ride from %v: %v", p, err)
		}
	}
}

func TestTooManyWaiting(t *testing.T) {
	d := New(testCity, Config{Cars: 1, MaxWaiting: 2, Patience: 5 * time.Second})
	defer d.Close()
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() { ask(ctx, d, centre) })
	}
	waitFor(t, "two riders waiting", func() bool { return d.Stats().Waiting == 2 })
	if _, _, err := ask(ctx, d, centre); !errors.Is(err, ErrBusy) {
		t.Errorf("third rider: %v", err)
	}
	cancel()
	wg.Wait()
	if s := d.Stats(); s.Waiting != 0 {
		t.Errorf("%d still waiting", s.Waiting)
	}
}

func TestClose(t *testing.T) {
	d := New(testCity, Config{Cars: 1})
	errc := make(chan error, 1)
	go func() {
		_, _, err := ask(context.Background(), d, centre)
		errc <- err
	}()
	waitFor(t, "a rider waiting", func() bool { return d.Stats().Waiting == 1 })
	d.Close()
	if err := <-errc; !errors.Is(err, ErrClosed) {
		t.Errorf("waiting rider: %v", err)
	}
	if _, _, err := ask(context.Background(), d, centre); !errors.Is(err, ErrClosed) {
		t.Errorf("rider after close: %v", err)
	}
	d.Close()
}
