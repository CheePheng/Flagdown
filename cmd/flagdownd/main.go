// Command flagdownd serves Flagdown's dispatcher over gRPC: cars report where
// they are, riders ask for a car, on the road map of Johor Bahru and Singapore.
// It answers the standard gRPC health check and server reflection, and on
// SIGTERM it stops taking riders, answers the ones waiting and drains.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"
	"google.golang.org/grpc/status"

	"github.com/CheePheng/Flagdown/city"
	"github.com/CheePheng/Flagdown/dispatch"
	flagdownv1 "github.com/CheePheng/Flagdown/gen/flagdown/v1"
)

func main() {
	var cfg dispatch.Config
	addr := flag.String("addr", ":50051", "address to listen on")
	strategy := flag.String("strategy", "together", "how riders get cars: nearest or together")
	flag.IntVar(&cfg.Cars, "cars", 10_000, "car IDs run from 0 to this, less one")
	flag.DurationVar(&cfg.MaxPickup, "max-pickup", 10*time.Minute, "the longest drive to a rider")
	flag.DurationVar(&cfg.Round, "round", 2*time.Second, "together: the time between matching rounds")
	flag.IntVar(&cfg.MaxRound, "max-round", 512, "together: the most riders in a round, oldest first")
	flag.DurationVar(&cfg.Patience, "patience", 30*time.Second, "how long a request waits for a car")
	flag.IntVar(&cfg.MaxWaiting, "max-waiting", 2000, "requests in hand before new ones are refused")
	drain := flag.Duration("drain", 10*time.Second, "how long calls in progress get to finish on shutdown")
	flag.Parse()

	switch *strategy {
	case "nearest":
		cfg.Strategy = dispatch.Nearest
	case "together":
		cfg.Strategy = dispatch.Together
	default:
		fmt.Fprintf(os.Stderr, "flagdownd: unknown strategy %q (nearest or together)\n", *strategy)
		os.Exit(2)
	}
	if err := run(*addr, cfg, *drain); err != nil {
		slog.Error("flagdownd stopped", "err", err)
		os.Exit(1)
	}
}

func run(addr string, cfg dispatch.Config, drain time.Duration) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	lis, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	d := dispatch.New(city.Default(), cfg)
	srv, hs := newServer(d)
	cfg = d.Config()
	slog.Info("serving", "addr", lis.Addr().String(), "strategy", cfg.Strategy.String(), "cars", cfg.Cars,
		"round", cfg.Round, "max_round", cfg.MaxRound, "patience", cfg.Patience, "searchers", cfg.Searchers)

	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(lis) }()
	select {
	case err := <-errc:
		d.Close()
		return err
	case <-ctx.Done():
	}

	// Stop: fail the health check so no new traffic is sent here, answer the
	// riders still waiting (they get Unavailable and can ask again elsewhere),
	// then let calls in progress finish.
	slog.Info("stopping", "stats", fmt.Sprintf("%+v", d.Stats()))
	hs.Shutdown()
	d.Close()
	done := make(chan struct{})
	go func() {
		srv.GracefulStop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(drain):
		srv.Stop()
	}
	return nil
}

// newServer puts the dispatcher, the health check and reflection on a gRPC
// server.
func newServer(d *dispatch.Dispatcher) (*grpc.Server, *health.Server) {
	srv := grpc.NewServer()
	flagdownv1.RegisterDispatchServer(srv, &service{d: d})
	hs := health.NewServer()
	hs.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)
	hs.SetServingStatus(flagdownv1.Dispatch_ServiceDesc.ServiceName, healthpb.HealthCheckResponse_SERVING)
	healthpb.RegisterHealthServer(srv, hs)
	reflection.Register(srv)
	return srv, hs
}

type service struct {
	flagdownv1.UnimplementedDispatchServer
	d *dispatch.Dispatcher
}

func (s *service) UpdateCar(_ context.Context, req *flagdownv1.UpdateCarRequest) (*flagdownv1.UpdateCarResponse, error) {
	at := req.GetAt()
	if at == nil {
		return nil, status.Error(codes.InvalidArgument, "at is required")
	}
	if err := s.d.UpdateCar(req.GetCarId(), at.GetLat(), at.GetLon(), req.GetAvailable()); err != nil {
		return nil, toStatus(err)
	}
	return &flagdownv1.UpdateCarResponse{}, nil
}

func (s *service) FinishTrip(_ context.Context, req *flagdownv1.FinishTripRequest) (*flagdownv1.FinishTripResponse, error) {
	at := req.GetAt()
	if at == nil {
		return nil, status.Error(codes.InvalidArgument, "at is required")
	}
	if err := s.d.FinishTrip(req.GetCarId(), at.GetLat(), at.GetLon()); err != nil {
		return nil, toStatus(err)
	}
	return &flagdownv1.FinishTripResponse{}, nil
}

func (s *service) RequestRide(ctx context.Context, req *flagdownv1.RequestRideRequest) (*flagdownv1.RequestRideResponse, error) {
	p := req.GetPickup()
	if p == nil {
		return nil, status.Error(codes.InvalidArgument, "pickup is required")
	}
	ride, ok, err := s.d.RequestRide(ctx, p.GetLat(), p.GetLon())
	if err != nil {
		return nil, toStatus(err)
	}
	res := &flagdownv1.RequestRideResponse{Assigned: ok, WaitedMs: int32(ride.Waited.Milliseconds())}
	if ok {
		res.CarId, res.PickupMs = ride.Car, int32(ride.Pickup.Milliseconds())
	}
	return res, nil
}

func (s *service) Stats(context.Context, *flagdownv1.StatsRequest) (*flagdownv1.StatsResponse, error) {
	st := s.d.Stats()
	return &flagdownv1.StatsResponse{
		Strategy:    st.Strategy,
		Requests:    st.Requests,
		Assigned:    st.Assigned,
		GaveUp:      st.GaveUp,
		Cancelled:   st.Cancelled,
		Conflicts:   st.Conflicts,
		Rounds:      st.Rounds,
		RoundMicros: st.RoundTime.Microseconds(),
		CarsFree:    int32(st.CarsFree),
		CarsBusy:    int32(st.CarsBusy),
		Waiting:     int32(st.Waiting),
	}, nil
}

// toStatus turns the dispatcher's errors into gRPC status codes.
func toStatus(err error) error {
	code := codes.Unknown
	switch {
	case errors.Is(err, dispatch.ErrNoSuchCar), errors.Is(err, dispatch.ErrOffMap):
		code = codes.InvalidArgument
	case errors.Is(err, dispatch.ErrNotOnTrip):
		code = codes.FailedPrecondition
	case errors.Is(err, dispatch.ErrBusy):
		code = codes.ResourceExhausted
	case errors.Is(err, dispatch.ErrClosed):
		code = codes.Unavailable
	default:
		return status.FromContextError(err).Err()
	}
	return status.Error(code, err.Error())
}
