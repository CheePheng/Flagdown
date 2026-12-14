// Command loadtest drives a running flagdownd the way a city would: a fleet of
// cars reporting where they are every few seconds, and riders asking for cars
// at a steady rate, each keeping their car for a trip and then letting it go.
//
// It keeps its own ledger of which cars are on a trip, so it can tell if the
// server ever sends a car to a second rider before the first has finished,
// and at the end it checks that every car came back. It prints its findings
// as one line, FLAGDOWN-REPORT followed by JSON, and exits 1 if anything went
// wrong.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"

	"github.com/CheePheng/Flagdown/city"
	flagdownv1 "github.com/CheePheng/Flagdown/gen/flagdown/v1"
)

type config struct {
	Addr     string        `json:"-"`
	Cars     int           `json:"cars"`
	Rate     float64       `json:"rides_per_second"`
	Duration time.Duration `json:"-"`
	Ping     time.Duration `json:"-"`
	Trip     time.Duration `json:"-"`
	Seed     uint64        `json:"seed"`
	Ready    time.Duration `json:"-"`

	DurationS float64 `json:"duration_s"`
	PingS     float64 `json:"ping_every_s"`
	TripS     float64 `json:"trip_s"`
}

func main() {
	var cfg config
	flag.StringVar(&cfg.Addr, "addr", "localhost:50051", "the dispatcher's address")
	flag.IntVar(&cfg.Cars, "cars", 2000, "cars in the fleet (IDs 0 to this, less one)")
	flag.Float64Var(&cfg.Rate, "rate", 50, "rides requested per second")
	flag.DurationVar(&cfg.Duration, "duration", 60*time.Second, "how long to keep requesting rides")
	flag.DurationVar(&cfg.Ping, "ping", 4*time.Second, "how often each car reports where it is")
	flag.DurationVar(&cfg.Trip, "trip", 30*time.Second, "how long a car keeps a rider, on average")
	flag.Uint64Var(&cfg.Seed, "seed", 1, "where riders and cars appear")
	flag.DurationVar(&cfg.Ready, "wait-ready", 2*time.Minute, "how long to wait for the dispatcher to come up")
	flag.Parse()
	cfg.DurationS, cfg.PingS, cfg.TripS = cfg.Duration.Seconds(), cfg.Ping.Seconds(), cfg.Trip.Seconds()

	r, err := run(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "loadtest:", err)
		os.Exit(1)
	}
	out, _ := json.Marshal(r)
	fmt.Println("FLAGDOWN-REPORT " + string(out))
	if len(r.Failures) > 0 {
		for _, f := range r.Failures {
			fmt.Fprintln(os.Stderr, "FAILED:", f)
		}
		os.Exit(1)
	}
}

// Percentiles of a set of timings, in milliseconds.
type Percentiles struct {
	N   int     `json:"n"`
	P50 float64 `json:"p50"`
	P90 float64 `json:"p90"`
	P99 float64 `json:"p99"`
	Max float64 `json:"max"`
}

func percentiles(d []time.Duration) Percentiles {
	if len(d) == 0 {
		return Percentiles{}
	}
	slices.Sort(d)
	at := func(q float64) float64 {
		return float64(d[min(len(d)-1, int(q*float64(len(d))))].Microseconds()) / 1000
	}
	return Percentiles{N: len(d), P50: at(0.50), P90: at(0.90), P99: at(0.99), Max: at(1)}
}

type report struct {
	Config config `json:"config"`
	Server struct {
		Strategy    string  `json:"strategy"`
		Requests    int64   `json:"requests"`
		Assigned    int64   `json:"assigned"`
		GaveUp      int64   `json:"gave_up"`
		Cancelled   int64   `json:"cancelled"`
		Conflicts   int64   `json:"conflicts"`
		Rounds      int64   `json:"rounds"`
		RoundMeanMS float64 `json:"round_mean_ms"`
		CarsFree    int32   `json:"cars_free"`
		CarsBusy    int32   `json:"cars_busy"`
		Waiting     int32   `json:"waiting"`
	} `json:"server"`
	Requested    int64            `json:"rides_requested"`
	Assigned     int64            `json:"rides_assigned"`
	NoCar        int64            `json:"rides_without_car"`
	Errors       map[string]int64 `json:"errors"`
	SecondRider  int64            `json:"cars_sent_to_a_second_rider"`
	TripsEnded   int64            `json:"trips_finished"`
	Updates      int64            `json:"car_updates"`
	RideMS       Percentiles      `json:"ride_ms"`       // from asking to having a car
	PickupMS     Percentiles      `json:"pickup_ms"`     // the car's drive to the rider
	UpdateMS     Percentiles      `json:"car_update_ms"` // one car reporting where it is
	AchievedRate float64          `json:"rides_per_second_requested"`
	Failures     []string         `json:"failures"`
}

type fleet struct {
	c       *city.City
	client  flagdownv1.DispatchClient
	streets []int32 // junctions a rider can stand at
	at      []atomic.Int32
	held    []atomic.Bool  // the ledger: which cars this test has a rider in
	asking  sync.WaitGroup // riders waiting for an answer
	cut     chan struct{}  // closed to end every trip early

	mu       sync.Mutex
	ride     []time.Duration
	pickup   []time.Duration
	update   []time.Duration
	errors   map[string]int64
	failures []string

	requested, assigned, noCar, second, ended, updates atomic.Int64
}

func (f *fleet) fail(format string, args ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.failures) < 20 {
		f.failures = append(f.failures, fmt.Sprintf(format, args...))
	}
}

func (f *fleet) countError(what string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.errors[what+" "+status.Code(err).String()]++
}

func (f *fleet) place(n int32) *flagdownv1.Place {
	lat, lon := f.c.LatLon(f.c.Nodes[n])
	return &flagdownv1.Place{Lat: lat, Lon: lon}
}

func run(cfg config) (*report, error) {
	conn, err := grpc.NewClient(cfg.Addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if err := waitReady(conn, cfg.Ready); err != nil {
		return nil, err
	}

	c := city.Default()
	f := &fleet{
		c:      c,
		client: flagdownv1.NewDispatchClient(conn),
		at:     make([]atomic.Int32, cfg.Cars),
		held:   make([]atomic.Bool, cfg.Cars),
		cut:    make(chan struct{}),
		errors: map[string]int64{},
	}
	for n := range c.Nodes {
		if c.Kerbside(int32(n)) {
			f.streets = append(f.streets, int32(n))
		}
	}
	rng := rand.New(rand.NewPCG(cfg.Seed, 0x666c6167))
	street := func() int32 { return f.streets[rng.IntN(len(f.streets))] }

	// Every car comes online somewhere in the city.
	for id := range cfg.Cars {
		f.at[id].Store(street())
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, 64)
	for id := range int32(cfg.Cars) {
		sem <- struct{}{}
		wg.Go(func() {
			defer func() { <-sem }()
			f.report(id)
		})
	}
	wg.Wait()

	// Cars keep reporting where they are, each every Ping, spread evenly.
	stopPings := make(chan struct{})
	var pings sync.WaitGroup
	pings.Go(func() {
		drift := rand.New(rand.NewPCG(cfg.Seed, 0x70696e67))
		every := cfg.Ping / time.Duration(cfg.Cars)
		next := time.Now()
		for id := int32(0); ; id = (id + 1) % int32(cfg.Cars) {
			next = next.Add(every)
			select {
			case <-stopPings:
				return
			case <-time.After(time.Until(next)):
			}
			if !f.held[id].Load() {
				// A free car drifts to the next junction down the road.
				if out := c.Out(f.at[id].Load()); len(out) > 0 {
					f.at[id].Store(c.To(out[drift.IntN(len(out))]))
				}
			}
			pings.Go(func() { f.report(id) })
		}
	})

	// Riders ask at a steady rate, whatever the answers: an open loop, so a
	// slow server faces the same demand as a fast one.
	start := time.Now()
	var riders sync.WaitGroup
	for k := 0; ; k++ {
		due := start.Add(time.Duration(float64(k) / cfg.Rate * float64(time.Second)))
		if due.Sub(start) >= cfg.Duration {
			break
		}
		time.Sleep(time.Until(due))
		from, to := street(), street()
		trip := cfg.Trip/2 + time.Duration(rng.Int64N(int64(cfg.Trip)+1))
		f.asking.Add(1)
		riders.Go(func() { f.rider(from, to, trip) })
	}
	elapsed := time.Since(start)

	// Once every rider has an answer, end the trips still running, so that
	// every car should then be free.
	f.asking.Wait()
	close(f.cut)
	riders.Wait()
	close(stopPings)
	pings.Wait()

	r := &report{Config: cfg, Errors: f.errors}
	st, err := f.client.Stats(context.Background(), &flagdownv1.StatsRequest{})
	if err != nil {
		return nil, fmt.Errorf("stats: %w", err)
	}
	s := &r.Server
	s.Strategy, s.Requests, s.Assigned, s.GaveUp, s.Cancelled = st.GetStrategy(), st.GetRequests(), st.GetAssigned(), st.GetGaveUp(), st.GetCancelled()
	s.Conflicts, s.Rounds, s.CarsFree, s.CarsBusy, s.Waiting = st.GetConflicts(), st.GetRounds(), st.GetCarsFree(), st.GetCarsBusy(), st.GetWaiting()
	if s.Rounds > 0 {
		s.RoundMeanMS = float64(st.GetRoundMicros()) / float64(s.Rounds) / 1000
	}
	r.Requested, r.Assigned, r.NoCar = f.requested.Load(), f.assigned.Load(), f.noCar.Load()
	r.SecondRider, r.TripsEnded, r.Updates = f.second.Load(), f.ended.Load(), f.updates.Load()
	r.RideMS, r.PickupMS, r.UpdateMS = percentiles(f.ride), percentiles(f.pickup), percentiles(f.update)
	r.AchievedRate = float64(r.Requested) / elapsed.Seconds()
	r.Failures = f.failures

	check := func(ok bool, format string, args ...any) {
		if !ok {
			r.Failures = append(r.Failures, fmt.Sprintf(format, args...))
		}
	}
	check(r.SecondRider == 0, "%d cars were sent to a second rider during a trip", r.SecondRider)
	check(len(r.Errors) == 0, "calls failed: %v", r.Errors)
	check(r.Assigned > 0, "no rider got a car")
	check(s.CarsBusy == 0, "%d cars are still busy after every trip ended", s.CarsBusy)
	check(s.Waiting == 0, "the server still holds %d requests", s.Waiting)
	check(s.Assigned == r.Assigned, "the server assigned %d rides, the riders received %d", s.Assigned, r.Assigned)
	check(r.TripsEnded == r.Assigned, "%d trips ended for %d rides", r.TripsEnded, r.Assigned)
	return r, nil
}

// report sends car id's position. A car on a trip stays busy on the server
// whatever it reports, so the test can always say it is available.
func (f *fleet) report(id int32) {
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := f.client.UpdateCar(ctx, &flagdownv1.UpdateCarRequest{CarId: id, At: f.place(f.at[id].Load()), Available: true})
	if err != nil {
		f.countError("UpdateCar", err)
		return
	}
	f.updates.Add(1)
	f.mu.Lock()
	f.update = append(f.update, time.Since(start))
	f.mu.Unlock()
}

// rider asks for a car at junction from, and if one comes, rides to junction
// to, which takes trip.
func (f *fleet) rider(from, to int32, trip time.Duration) {
	f.requested.Add(1)
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := f.client.RequestRide(ctx, &flagdownv1.RequestRideRequest{Pickup: f.place(from)})
	took := time.Since(start)
	f.asking.Done()
	if err != nil {
		f.countError("RequestRide", err)
		return
	}
	if !res.GetAssigned() {
		f.noCar.Add(1)
		return
	}
	f.assigned.Add(1)
	car := res.GetCarId()
	f.mu.Lock()
	f.ride = append(f.ride, took)
	f.pickup = append(f.pickup, time.Duration(res.GetPickupMs())*time.Millisecond)
	f.mu.Unlock()
	if car < 0 || int(car) >= len(f.held) {
		f.fail("the server sent car %d, which isn't in the fleet", car)
		return
	}
	if !f.held[car].CompareAndSwap(false, true) {
		f.second.Add(1)
		f.fail("car %d was sent to a second rider during a trip", car)
		return
	}
	select {
	case <-time.After(trip):
	case <-f.cut:
	}
	// The ledger lets the car go before the server does, so a car the server
	// sends again too soon is caught.
	f.at[car].Store(to)
	f.held[car].Store(false)
	fctx, fcancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer fcancel()
	if _, err := f.client.FinishTrip(fctx, &flagdownv1.FinishTripRequest{CarId: car, At: f.place(to)}); err != nil {
		f.countError("FinishTrip", err)
		return
	}
	f.ended.Add(1)
}

// waitReady waits until the dispatcher's health check says it is serving.
func waitReady(conn *grpc.ClientConn, limit time.Duration) error {
	health := healthpb.NewHealthClient(conn)
	end := time.Now().Add(limit)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		res, err := health.Check(ctx, &healthpb.HealthCheckRequest{Service: "flagdown.v1.Dispatch"})
		cancel()
		if err == nil && res.GetStatus() == healthpb.HealthCheckResponse_SERVING {
			return nil
		}
		if time.Now().After(end) {
			return fmt.Errorf("the dispatcher at %s isn't serving after %v: %v", conn.Target(), limit, err)
		}
		if status.Code(err) == codes.Unimplemented {
			return fmt.Errorf("%s has no health check", conn.Target())
		}
		time.Sleep(time.Second)
	}
}
