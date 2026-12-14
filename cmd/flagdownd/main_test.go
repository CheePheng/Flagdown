package main

import (
	"context"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/CheePheng/Flagdown/city"
	"github.com/CheePheng/Flagdown/dispatch"
	flagdownv1 "github.com/CheePheng/Flagdown/gen/flagdown/v1"
)

// A street in the middle of Johor Bahru.
var jb = &flagdownv1.Place{Lat: 1.4627, Lon: 103.7647}

// TestService runs the service over an in-memory connection, through the
// generated client, as a caller elsewhere would.
func TestService(t *testing.T) {
	d := dispatch.New(city.Default(), dispatch.Config{Strategy: dispatch.Nearest, Cars: 2})
	srv, hs := newServer(d)
	lis := bufconn.Listen(1 << 20)
	go srv.Serve(lis)
	t.Cleanup(func() {
		srv.Stop()
		d.Close()
	})
	conn, err := grpc.NewClient("passthrough:///flagdownd",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	client := flagdownv1.NewDispatchClient(conn)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	health := healthpb.NewHealthClient(conn)
	for _, name := range []string{"", "flagdown.v1.Dispatch"} {
		res, err := health.Check(ctx, &healthpb.HealthCheckRequest{Service: name})
		if err != nil || res.GetStatus() != healthpb.HealthCheckResponse_SERVING {
			t.Fatalf("health of %q: %v, %v", name, res, err)
		}
	}

	wantCode := func(what string, err error, want codes.Code) {
		t.Helper()
		if got := status.Code(err); got != want {
			t.Errorf("%s: %v (%v), want %v", what, got, err, want)
		}
	}
	_, err = client.UpdateCar(ctx, &flagdownv1.UpdateCarRequest{CarId: 2, At: jb, Available: true})
	wantCode("unknown car", err, codes.InvalidArgument)
	_, err = client.UpdateCar(ctx, &flagdownv1.UpdateCarRequest{CarId: 0, Available: true})
	wantCode("car with no place", err, codes.InvalidArgument)
	_, err = client.RequestRide(ctx, &flagdownv1.RequestRideRequest{Pickup: &flagdownv1.Place{Lat: 0, Lon: 0}})
	wantCode("ride off the map", err, codes.InvalidArgument)

	short, stop := context.WithTimeout(ctx, 200*time.Millisecond)
	_, err = client.RequestRide(short, &flagdownv1.RequestRideRequest{Pickup: jb})
	stop()
	wantCode("ride with no cars about", err, codes.DeadlineExceeded)

	_, err = client.UpdateCar(ctx, &flagdownv1.UpdateCarRequest{CarId: 1, At: jb, Available: true})
	wantCode("car 1 online", err, codes.OK)
	_, err = client.FinishTrip(ctx, &flagdownv1.FinishTripRequest{CarId: 1, At: jb})
	wantCode("finishing with no trip", err, codes.FailedPrecondition)
	ride, err := client.RequestRide(ctx, &flagdownv1.RequestRideRequest{Pickup: jb})
	if err != nil || !ride.GetAssigned() || ride.GetCarId() != 1 || ride.GetPickupMs() > 60_000 {
		t.Fatalf("ride: %v, %v; want car 1, a minute away at most", ride, err)
	}
	_, err = client.FinishTrip(ctx, &flagdownv1.FinishTripRequest{CarId: 1, At: jb})
	wantCode("finishing the trip", err, codes.OK)

	st, err := client.Stats(ctx, &flagdownv1.StatsRequest{})
	if err != nil || st.GetStrategy() != "nearest" || st.GetRequests() != 3 || st.GetAssigned() != 1 ||
		st.GetCancelled() != 1 || st.GetCarsFree() != 1 || st.GetWaiting() != 0 {
		t.Fatalf("stats: %v, %v", st, err)
	}

	// Shutting down fails the health check and answers riders still waiting.
	_, err = client.UpdateCar(ctx, &flagdownv1.UpdateCarRequest{CarId: 1, At: jb, Available: false})
	wantCode("car 1 offline", err, codes.OK)
	errc := make(chan error, 1)
	go func() {
		_, err := client.RequestRide(ctx, &flagdownv1.RequestRideRequest{Pickup: jb})
		errc <- err
	}()
	for d.Stats().Waiting == 0 {
		select {
		case err := <-errc:
			t.Fatalf("the rider's call ended before shutdown: %v", err)
		case <-time.After(5 * time.Millisecond):
		}
	}
	hs.Shutdown()
	d.Close()
	wantCode("rider waiting at shutdown", <-errc, codes.Unavailable)
	res, err := health.Check(ctx, &healthpb.HealthCheckRequest{})
	if err != nil || res.GetStatus() != healthpb.HealthCheckResponse_NOT_SERVING {
		t.Fatalf("health after shutdown: %v, %v", res, err)
	}
}
