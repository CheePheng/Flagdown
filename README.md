# Flagdown

A ride-hailing dispatch engine in Go, running on the real roads of Johor Bahru and Singapore.

The same 600 cars and the same riders are dispatched two ways at once:

- **Nearest car**: each rider, in the order they asked, gets the nearest free car straight away.
- **Match together**: every 2 seconds, everyone waiting is paired with the free cars in one go,
  so that the total time cars spend driving to riders is as small as it can be.

When cars are plentiful the two ways send the same cars. When cars run short (rush hour, rain), the
nearest car is often the one the next rider needed, and that rider then gets a car from much
farther away. Matching everyone at once avoids most of those long, empty drives.

The page runs the engine in your browser as WebAssembly. You can call a ride and watch both
fleets send you a car: **https://flagdown.doctorwilddoctorwild.workers.dev**

![The page: 600 cars on the roads of Johor Bahru and Singapore, and a table comparing the average wait under each way of dispatching](docs/images/page.jpg)

The same dispatcher also runs as a gRPC service, which CI puts in a container and load-tests in
Kubernetes on every push ([as a service](#as-a-service)).

## Results

Each run measures 60 minutes, after 60 minutes for the city to settle, with 600 cars in each fleet
and a different random seed: 40 runs per kind of hour. Measured by GitHub Actions on 14 December
2026 ([run 49230727567](https://github.com/CheePheng/Flagdown/actions/runs/49230727567), commit
7ae3b02). CI measures again on every push to `main` and publishes the report on the
[`proof` branch](https://github.com/CheePheng/Flagdown/blob/proof/proof.json), which the page shows.

| Hour | Cars busy | Average wait, nearest car | Average wait, matched together | Change (95% range) | Gave up waiting | Driven empty per pickup | Together was faster |
|---|---|---|---|---|---|---|---|
| Ordinary | 68% | 3:07 | 3:04 | −1.6% (−2.4 to −0.9) | 1.6% → 1.7% | 2.02 → 1.98 km | 29 of 40 |
| Rush hour | 94% | 7:30 | 5:24 | −27.4% (−29.6 to −25.2) | 11.6% → 7.6% | 3.82 → 2.90 km | 40 of 40 |
| Rush hour in the rain | 96% | 8:38 | 5:50 | −32.3% (−32.7 to −32.0) | 29.7% → 22.2% | 3.37 → 2.23 km | 40 of 40 |

## How it works

- **Roads** (`city/`, `tools/mapbuild/`): 48,651 junctions and 58,101 road pieces from
  OpenStreetMap, motorways down to tertiary roads, kept to the part where every place can reach
  every other. The Causeway and the Second Link are found by where they cross the water, and the
  map build fails if removing them doesn't split the map in two. The map is an 840 KB file built
  into the engine.
- **One search per rider** (`city/route.go`): when someone asks, a reverse Dijkstra search from
  their pickup, cut off at 10 minutes of driving, gives the time from every junction. The time from
  any free car is then a lookup, so matching rounds need no more searches. Trips use A*.
- **Matching together** (`match/`): an assignment problem, solved with the Hungarian method
  (shortest augmenting paths). Each rider can also wait for the next round, priced so that long
  waits count for more. When riders outnumber cars it solves the problem turned around.
- **The city** (`sim/`): riders appear at random (Poisson) around busy places, and give up after 2
  to 4 minutes without a car. A ride's two ends are drawn so that a ride from A to B is exactly as
  likely as one from B to A, so cars don't pile up anywhere. Rush hour brings more riders and slower
  roads, rain more of both, and a jam slows the two crossings.
- **The same city everywhere**: time is whole milliseconds and distance whole decimetres, with a
  seeded random source and a portable logarithm, so a run with the same seed and the same taps plays
  out identically natively and as WebAssembly. `TestGolden` pins one run to a digest.
- **It opens mid-rush**: the gap takes about an hour of city time to open
  (`go run ./cmd/proof -timeline`). So the build plays 90 minutes of rush hour (`cmd/snapshot`) and
  saves the whole city (about 170 KB), and the page carries on from there. `TestSaveLoad` checks that
  a loaded city plays on exactly as one that never stopped.

On the author's PC (Go 1.27.5, `go test -bench .`): a rider's search takes 0.38 ms and reaches
7,159 junctions; one matching round of 60 riders and 120 cars 0.04 ms; a minute of rush hour with
both fleets 21 ms.

## As a service

The dispatcher also runs as a gRPC service that many callers use at once
([`proto/flagdown/v1/dispatch.proto`](proto/flagdown/v1/dispatch.proto)): cars report where they
are (`UpdateCar`, `FinishTrip`), riders ask for a car (`RequestRide`), and `Stats` counts what it
has done.

- **No car sent twice** (`dispatch/`): each car's state (its junction, trip number and status) is
  one 64-bit word, changed only by compare-and-swap. The matcher claims a car only if it is still
  exactly as it saw it, so a claim can't race with the car moving, going offline or being claimed
  by anyone else. A rider who gives up and an answer that arrives race on one more compare-and-swap,
  so no car goes to someone who has left, and a car sent just as its caller's deadline passes is
  freed again.
- **One matcher, many searches**: a single goroutine owns the queue of waiting riders and runs
  either way of dispatching, with the same solver as the simulation. The searches it needs run as
  requests arrive, on a fixed pool (one per CPU), so memory stays flat; past `-max-waiting`
  requests in hand, new ones get `RESOURCE_EXHAUSTED`.
- **Server** (`cmd/flagdownd`): gRPC health checks and reflection. On SIGTERM it fails its health
  check, answers waiting riders with `UNAVAILABLE` so they can ask again, and drains.
- **Container and cluster** (`Dockerfile`, `deploy/k8s/`): a distroless image that runs as a
  non-root user, with base images pinned by digest; Deployments with gRPC probes, a read-only root
  filesystem and no added privileges. One replica each, on purpose: a dispatcher keeps the city in
  memory, so two would each see half of it. Growing past one means splitting the city into regions.
- **Load test** (`cmd/loadtest`): an open loop of riders and car position reports that keeps its
  own record of which cars are on a trip, so it would see a car sent to a second rider. It also
  fails if any call fails or a car is left busy at the end.

On every push, CI builds the image, starts both dispatchers in a Kubernetes cluster (kind) and
load-tests them at once, for 60 seconds each: 4,000 cars reporting where they are every 4 seconds
and 100 riders a second asking for a car. Measured by GitHub Actions on 14 December 2026
([run 49245816661](https://github.com/CheePheng/Flagdown/actions/runs/49245816661), commit
5c85706, Kubernetes v1.37.0 on a runner with 4 CPUs and 15 GB of memory). CI measures again on
every push to `main`; the latest report is `loadtest.json` on the
[`proof` branch](https://github.com/CheePheng/Flagdown/blob/proof/loadtest.json).

| | Nearest car | Matched together |
|---|---|---|
| Riders who asked | 6,000 | 6,000 |
| Riders who got a car | 6,000 | 5,999 |
| Cars sent to a second rider | 0 | 0 |
| Time to an answer, median | 0.7 ms | 1.0 s |
| Time to an answer, slowest 1 in 100 | 1.8 ms | 2.0 s |
| Car reporting its position, slowest 1 in 100 | 1.4 ms | 1.5 ms |

Matching together answers at its next round, every 2 seconds, so its riders hear back about a
second later.

## Run it

Needs Go 1.27 and Node (tested with Node 26).

```sh
go test ./...                 # the engine's tests
go run ./cmd/proof -runs 16   # the results table
npm install
npm run dev                   # the page, at http://localhost:5173
npm run build && npm run preview
npm run check                 # browser checks against the preview (installed Edge or Chrome)
```

`scripts/engine.mjs` (run by `dev` and `build`) saves the start city, builds the engine to
WebAssembly and takes the results from CI when it can, otherwise it measures them locally.

The service:

```sh
go run ./cmd/flagdownd -strategy together   # gRPC on :50051 (-strategy nearest for the other way)
go run ./cmd/loadtest -duration 30s         # in a second terminal: cars and riders against it
```

In Kubernetes, as CI runs it (needs Docker, kind and kubectl):

```sh
docker build -t flagdown:local .
kind create cluster && kind load docker-image flagdown:local
kubectl apply -f deploy/k8s/flagdownd.yaml
kubectl -n flagdown rollout status deployment/flagdownd-together
kubectl apply -f deploy/k8s/loadtest.yaml
kubectl -n flagdown logs -f job/loadtest-together
```

After changing `proto/`, regenerate `gen/` with
`go run github.com/bufbuild/buf/cmd/buf@v1.76.0 generate`; CI checks the two match.

## Credits

Map data © OpenStreetMap contributors, available under the Open Database License (ODbL):
https://www.openstreetmap.org/copyright. `city/data/jbsg.city` is a derived database under the same
licence.

Flagdown is a simulation: no real cars, riders or ride company. Code under the MIT licence
(`LICENSE`).
