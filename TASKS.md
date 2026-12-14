# TASKS

Last updated: 2026-12-14. Public at https://github.com/CheePheng/Flagdown.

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
- Benchmarks on this PC: rider search 0.38 ms, matching 60x120 0.04 ms, a rush-hour minute with
  both fleets 21 ms.
- CI (`.github/workflows/ci.yml`) green on 7ae3b02 (run 49230727567): gofmt, vet, `go test -race`,
  the `sim` tests as WebAssembly under Node 26, 30 s of fuzzing each for the matcher and the map
  decoder, benchmarks, 40 runs per hour published on the `proof` branch (136.6 s), the page built
  with them and its 18 browser checks in Chrome. Results (in the README): rush hour −27.4% average
  wait (40 of 40 runs), rain −32.3%, ordinary −1.6%.
- Hosting files: `wrangler.jsonc` (assets-only Worker `flagdown`), `web/public/_headers` (CSP with
  `'wasm-unsafe-eval'` and the portfolio in `frame-ancestors`), `scripts/deploy.mjs` (refuses
  unless pushed and CI measured this engine; builds, deploys, checks the live page).
- Live 2026-12-14 at https://flagdown.doctorwilddoctorwild.workers.dev (version df02dd7e, wrangler
  4.173.1): CSP and cache headers as in `_headers`; `web/checks/page.mjs` against it: 18 of 18,
  no console errors, results credited to CI run 49230727567. A first check run failed when the
  visitor's ride gave up in one fleet, a real outcome at 98% busy; the check now accepts it as
  long as one fleet sends a car.
- CI failed once, on 98c8a22 (run 49232383446): the fuzzer crashed the map decoder. A junction
  far enough away overflowed the int32 size of the grid behind `Nearest`, and `make` panicked
  ("makeslice: len out of range"); other distances asked for hundreds of megabytes. `Decode` now
  refuses a map wider than 500 km either way (`TestDecodeVastMap`, which panics on the old
  decoder), and a failed fuzz step prints its input as an annotation, which can be read without
  signing in (the log can't). The real map is unaffected: same golden digest.
  With the fix, CI is green on 9f2a1f3 (run 49237043182) with the same results as before, and
  3 minutes of each fuzzer on this PC found nothing (22 million and 19 million inputs).
- In the portfolio since 2026-12-14 (`../WebsiteShowcase`, commits 811f1f0 and 8ad54a0, live
  version 8efbfbd5): the third demo of the Integrations tab and of the home page's Integrations
  section, Go among the languages, and second in the CV's projects (public and private copies,
  still two pages). Checked live: the Integrations checks pass, and a tap on the map inside the
  portfolio's viewer calls a ride that both fleets answer, at 1440 and 390 wide.
- gRPC service written (2026-12-14): `dispatch` (the dispatcher: one atomic word per car, claims
  by compare-and-swap, one matcher goroutine, a fixed pool of searchers), `cmd/flagdownd` (gRPC,
  health, reflection, drains on SIGTERM), `cmd/loadtest` (an open loop of riders and car pings
  with its own ledger of cars on a trip), `Dockerfile`, `deploy/k8s`, and CI jobs for buf and
  for kind. The owner approved one run of buf, which generated `gen/`; CI now checks `gen/`
  matches the `.proto`. Locally, on this PC: 200 rides a second with 8,000 cars on each strategy,
  no car sent twice.
- CI green on 5c85706 (run 49245816661), every job including the new ones: in kind (Kubernetes
  v1.37.0, 4 CPUs), 60 s of 4,000 cars and 100 riders a second against each strategy at once.
  Nearest: 6,000 of 6,000 rides, answer median 0.67 ms, p99 1.8 ms. Together: 5,999 of 6,000
  (one gave up with no car in reach), median 1.0 s, p99 2.0 s (it answers at the next 2 s round),
  12 ms a round. No car sent twice, no failed call, no car left busy. The simulation's results
  are unchanged. The publish job now writes `proof.json` and `loadtest.json` together, only
  when both jobs pass.

## Owner decisions

- 2026-12-14: the owner chose Flagdown from three Go showcase ideas and created the public repo
  https://github.com/CheePheng/Flagdown (empty). Cost: nothing (GitHub Actions on a public repo,
  Cloudflare static assets).
- 2026-12-14: the owner approved the name and the look ("ok go ahead") and said pushes and deploys
  need no asking.

- The service is on the page ("As a service, under load", from `loadtest.json` on the proof
  branch) and in the README since 592f9bb (CI green, run 49247421631); deployed as version
  40b74242, and all 19 page checks pass against the live address. The portfolio entry and both
  CVs say so (`../WebsiteShowcase`, dd38c6e).
- Found on that deploy: `web/checks/page.mjs` skipped its first argument unless `--shots` was
  given, so it always checked http://localhost:4180/ and the deploy script's live check never
  checked the live address (earlier deploys passed it only because a preview happened to be
  running). Fixed; it now prints the address it checks.

## Next

Nothing open. Ideas if it grows: split the city into regions (one dispatcher each) to show
scaling past one replica; stream car positions instead of unary calls.
