# TASKS

Last updated: 2026-12-14. Nothing is committed or pushed yet.

## Status

- The engine is built and tested (2026-12-14): the map (`tools/mapbuild`, `city/`), routing,
  the matcher (`match/`), the two-fleet city (`sim/`), save and load of a whole city, the results
  tool (`cmd/proof`) and the start-city tool (`cmd/snapshot`). `go test ./...` passes; the `sim`
  tests also pass compiled to WebAssembly under Node 26 (13.7 s), with the same golden digest
  (`a5258465dbe25fcb`) and the same start city (174,214 bytes) as natively.
- The page (`web/`) is built: map, two scoreboards, a visitor's ride, rush hour, rain and a
  Causeway jam, the results table and a section for engineers. `npm run check` against
  `npm run preview`: 18 of 18 (Edge, 1440x900 and 390x844), screenshots checked by eye.
- 2026-12-14 calibration: rides were made symmetric (equal flow both ways, so cars stopped piling
  up in Johor Bahru), the share of rides is set per side (20% within Johor Bahru, 5% across), and
  28 riders a minute in an ordinary hour. The nearest-car fleet takes about an hour of city time to
  fall behind (`go run ./cmd/proof -timeline`), so the page opens on a city saved after 90 minutes
  of rush hour, and the results measure 60 minutes after a 60-minute settle.
- Results, local, 16 runs (in the README): rush hour −26.2% average wait (16 of 16 runs), rain
  −32.6%, ordinary −1.8%. Benchmarks on this PC: rider search 0.38 ms, matching 60x120 0.04 ms,
  a rush-hour minute with both fleets 21 ms.

## Owner decisions

- 2026-12-14: the owner chose Flagdown from three Go showcase ideas and created the public repo
  https://github.com/CheePheng/Flagdown (empty). Cost: nothing (GitHub Actions on a public repo,
  Cloudflare static assets).
- 2026-12-14: the owner approved the name and the look ("ok go ahead") and said pushes and deploys
  need no asking.

## Next

1. CI, push, deploy.
2. A gRPC dispatch service (`cmd/flagdownd`): the same matcher behind a striped index of free
   cars, a compare-and-swap claim, a batcher, gRPC health and graceful shutdown; a load test.
3. Dockerfile and Kubernetes manifests.
4. GitHub Actions: vet, gofmt, `go test -race`, the `sim` tests as WebAssembly under Node, a fuzz
   smoke, the benchmarks, `cmd/proof -runs 40` published to the `proof` branch, the image built,
   and a kind cluster running the load test.
5. Hosting: an assets-only Worker `flagdown` (wrangler.jsonc, `scripts/deploy.mjs`), deployed from
   this PC; live checks. The proof the page shows must come from CI on the deployed commit.
6. Only once 2 to 4 run in CI: say so on the page and in the README.
7. Portfolio entry in `../WebsiteShowcase` (its own CLAUDE.md), with the owner's approval.
