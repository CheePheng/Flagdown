# CLAUDE.md

Flagdown is a ride-hailing dispatch engine in Go, shown on a static page where the engine runs in
the visitor's browser as WebAssembly. It is an independent, open-source showcase project. Status,
decisions and what is next: `TASKS.md`. Keep it up to date as you work.

## Hard rules

- No real ride-hailing companies (names, branding, colours) in code, copy or data. It is a
  simulation and says so.
- Every number the page or the README publishes comes from a real run, with its date and where it
  ran. Never fabricate, round up or hand-edit a result. Don't claim what isn't built yet (gRPC,
  Docker, Kubernetes) until it runs in CI.
- Keep the OpenStreetMap credit (ODbL) on the page and in the README.
- Keep personal context out of tracked files.
- Pushes to `main` and Flagdown's own deploys need no asking (2026-12-14). Ask the owner before any
  spend, deploying anything else, creating repos, adding secrets or force pushing. Commits use the
  noreply address set in this repo's git config.

## Environment (Windows dev machine)

- Go 1.27.5 is unzipped at `C:\Users\PC\sdk\go1.27.5`, not on PATH. In PowerShell:
  `$env:Path = 'C:\Users\PC\sdk\go1.27.5\bin;' + $env:Path`. `scripts/engine.mjs` finds it itself.
- No Docker or WSL; `go test -race` needs cgo. Both run in CI only.
- The engine's tests as WebAssembly: `GOOS=js GOARCH=wasm go test -c -o .cache/sim_test.wasm ./sim`,
  then from `sim/`: `node <GOROOT>/lib/wasm/wasm_exec_node.js ../.cache/sim_test.wasm -test.v`.
  From PowerShell write flags as `-test.run=Name` (a regex with `|` gets mangled).
- Changing anything in `sim/` changes `TestGolden` (`go test ./sim -run TestGolden -update`) and
  the start city; rebuild the page (`npm run build`) and rerun `npm run check`.
- Run gofmt before finishing. LF line endings.
