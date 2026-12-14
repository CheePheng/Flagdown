// Deploys the page to Cloudflare (the assets-only Worker in wrangler.jsonc) and checks it live.
//
// It refuses unless the tree is committed and pushed, and CI's results (the proof branch) were
// measured on this code: the commit they name must have the same engine and service code as HEAD.
import { execFileSync, execSync } from "node:child_process";
import { rmSync } from "node:fs";

const site = "https://flagdown.doctorwilddoctorwild.workers.dev/";
const env = { ...process.env, GCM_INTERACTIVE: "never", WRANGLER_SEND_METRICS: "false" };
const git = (...args) => execFileSync("git", args, { encoding: "utf8", env }).trim();
const run = (command) => execSync(command, { stdio: "inherit", env }); // through the shell, so npm and npx resolve on Windows
const fail = (why) => {
  console.error(`deploy: ${why}`);
  process.exit(1);
};

if (git("status", "--porcelain")) fail("commit first: the tree has changes");
git("fetch", "--quiet", "origin", "main", "proof");
if (git("rev-parse", "HEAD") !== git("rev-parse", "origin/main")) fail("push first: HEAD is not origin/main");
const proof = JSON.parse(git("show", "origin/proof:proof.json"));
try {
  execFileSync("git", ["diff", "--quiet", proof.commit, "HEAD", "--", "city", "match", "sim", "cmd/proof", "go.mod"]);
} catch {
  fail(`CI's results are for ${proof.commit.slice(0, 7)} and the engine has changed since: wait for CI on this commit`);
}
console.log(`results from CI run ${proof.run_url} (commit ${proof.commit.slice(0, 7)})`);
const loadtest = JSON.parse(git("show", "origin/proof:loadtest.json"));
try {
  execFileSync("git", ["diff", "--quiet", loadtest.commit, "HEAD", "--", "city", "match", "dispatch", "gen", "cmd/flagdownd", "cmd/loadtest", "deploy", "Dockerfile", "go.mod"]);
} catch {
  fail(`CI's load test is for ${loadtest.commit.slice(0, 7)} and the service has changed since: wait for CI on this commit`);
}

// The build takes both from the proof branch.
rmSync("web/src/generated/proof.json", { force: true });
rmSync("web/src/generated/loadtest.json", { force: true });
run("npm run build");
run("npx wrangler deploy");

// A new Worker's address can take a minute to answer.
let res;
for (let i = 0; i < 12; i++) {
  res = await fetch(site);
  if (res.ok) break;
  await new Promise((r) => setTimeout(r, 10_000));
}
const csp = res.headers.get("content-security-policy") ?? "";
if (!res.ok || !csp.includes("'wasm-unsafe-eval'")) fail(`live page: ${res.status}, CSP "${csp}"`);
execFileSync(process.execPath, ["web/checks/page.mjs", site], { stdio: "inherit" });
console.log(`live at ${site}`);
