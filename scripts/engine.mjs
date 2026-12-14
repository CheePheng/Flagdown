// Builds the Go engine for the page: engine.wasm and Go's wasm_exec.js into
// web/src/generated/, plus the test results the page shows: proof.json (the
// simulation) and loadtest.json (the service in Kubernetes).
// First it saves the city the page opens on (cmd/snapshot), which the engine
// embeds.
//
// The results come from CI when they can: the "proof" branch holds the latest
// report CI made on main. Without it (before the first push, or offline) the
// proof is run here and the page says it was measured locally. The load test
// needs a cluster, so without CI's the page leaves that section out.
import { execFileSync } from "node:child_process";
import { copyFileSync, existsSync, mkdirSync, readdirSync, writeFileSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";

const root = new URL("..", import.meta.url).pathname.replace(/^\/([A-Za-z]:)/, "$1");
const out = join(root, "web", "src", "generated");
mkdirSync(out, { recursive: true });

export function findGo() {
  if (process.env.GO) return process.env.GO;
  try {
    execFileSync("go", ["version"], { stdio: "ignore" });
    return "go";
  } catch {}
  const sdk = join(homedir(), "sdk");
  const exe = process.platform === "win32" ? "go.exe" : "go";
  const found = existsSync(sdk)
    ? readdirSync(sdk).filter((d) => /^go\d/.test(d)).sort((a, b) => a.localeCompare(b, undefined, { numeric: true }))
    : [];
  if (found.length) return join(sdk, found.at(-1), "bin", exe);
  throw new Error("Go not found: install it, put it on PATH, or set GO to its path");
}

const go = findGo();
const run = (args, env = {}) =>
  execFileSync(go, args, { cwd: root, env: { ...process.env, ...env }, stdio: ["ignore", "pipe", "inherit"] }).toString().trim();

console.log(run(["run", "./cmd/snapshot"]));
run(["build", "-trimpath", "-ldflags=-s -w", "-o", join(out, "engine.wasm"), "./cmd/engine"], { GOOS: "js", GOARCH: "wasm" });
copyFileSync(join(run(["env", "GOROOT"]), "lib", "wasm", "wasm_exec.js"), join(out, "wasm_exec.js"));
console.log("engine.wasm and wasm_exec.js built");

const proof = join(out, "proof.json");
if (process.argv.includes("--local-proof") || !existsSync(proof)) {
  let fromCI = null;
  if (!process.argv.includes("--local-proof")) {
    try {
      execFileSync("git", ["fetch", "--quiet", "origin", "proof"], { cwd: root, stdio: "ignore", env: { ...process.env, GCM_INTERACTIVE: "never" } });
      fromCI = execFileSync("git", ["show", "FETCH_HEAD:proof.json"], { cwd: root }).toString();
    } catch {}
  }
  if (fromCI) {
    writeFileSync(proof, fromCI);
    console.log("proof.json taken from CI (the proof branch)");
  } else {
    run(["run", "./cmd/proof", "-runs", "16", "-out", proof]);
    console.log("proof.json measured locally");
  }
}

const loadtest = join(out, "loadtest.json");
if (!existsSync(loadtest)) {
  try {
    execFileSync("git", ["fetch", "--quiet", "origin", "proof"], { cwd: root, stdio: "ignore", env: { ...process.env, GCM_INTERACTIVE: "never" } });
    writeFileSync(loadtest, execFileSync("git", ["show", "FETCH_HEAD:loadtest.json"], { cwd: root, stdio: ["ignore", "pipe", "ignore"] }));
    console.log("loadtest.json taken from CI (the proof branch)");
  } catch {
    console.log("no load test from CI yet: the page leaves that section out");
  }
}
