// Renders the service's load test, which CI runs in a Kubernetes cluster
// (loadtest.json: cmd/loadtest against cmd/flagdownd, see .github/workflows/ci.yml).

interface Timing {
  n: number;
  p50: number;
  p90: number;
  p99: number;
  max: number;
}
interface Run {
  config: { cars: number; rides_per_second: number; duration_s: number; ping_every_s: number; trip_s: number };
  server: { strategy: string; conflicts: number; rounds: number; round_mean_ms: number };
  rides_requested: number;
  rides_assigned: number;
  cars_sent_to_a_second_rider: number;
  car_updates: number;
  ride_ms: Timing;
  car_update_ms: Timing;
}
export interface LoadTest {
  commit: string;
  run_url: string;
  kubernetes: string;
  machine: string;
  nearest: Run;
  together: Run;
}

const count = (x: number) => x.toLocaleString("en-GB");
const ms = (x: number) => (x >= 1000 ? `${(x / 1000).toFixed(1)} s` : x >= 10 ? `${Math.round(x)} ms` : `${x.toFixed(1)} ms`);
const esc = (s: string) => s.replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" })[c]!);

export function renderService(el: HTMLElement, t: LoadTest) {
  const c = t.nearest.config;
  const machine = t.machine.replace(/^(\d+) CPUs, (\d+) GB$/, "$1 CPUs and $2 GB of memory"); // older reports
  const rides = t.nearest.rides_assigned + t.together.rides_assigned;
  const twice = t.nearest.cars_sent_to_a_second_rider + t.together.cars_sent_to_a_second_rider;
  const row = (label: string, f: (r: Run) => string, good = false) =>
    `<tr><th scope="row">${label}</th>${[t.nearest, t.together]
      .map((r, i) => `<td data-label="${i ? "Matched together" : "Nearest car"}"${good ? ' class="good"' : ""}>${f(r)}</td>`)
      .join("")}</tr>`;
  el.innerHTML = `
    <h2>As a service, under load</h2>
    <p class="lead">The same dispatcher also runs as a gRPC service. On every change, CI builds it into a container, starts one for each way in a
      Kubernetes cluster and gives each a minute of load: ${count(c.cars)} cars reporting where they are every ${c.ping_every_s} seconds, and
      ${c.rides_per_second} riders a second asking for a car. ${
        twice === 0
          ? `The test keeps its own record of which cars are on a trip, and across all <strong>${count(rides)} rides, no car was sent to a second rider</strong>.`
          : ""
      }</p>
    <div class="table">
      <table>
        <thead><tr>
          <th scope="col">${c.duration_s} seconds of load</th>
          <th scope="col">Nearest car</th>
          <th scope="col">Matched together</th>
        </tr></thead>
        <tbody>
          ${row("Riders who asked", (r) => count(r.rides_requested))}
          ${row("Riders who got a car", (r) => count(r.rides_assigned))}
          ${row("Cars sent to a second rider", (r) => count(r.cars_sent_to_a_second_rider), true)}
          ${row("Time to an answer, median", (r) => ms(r.ride_ms.p50))}
          ${row("Time to an answer, slowest 1 in 100", (r) => ms(r.ride_ms.p99))}
          ${row("Car reporting its position, slowest 1 in 100", (r) => ms(r.car_update_ms.p99))}
        </tbody>
      </table>
    </div>
    <p class="source">Matching together answers at its next round, every 2 seconds, so its riders hear back about a second later. Each car is one
      64-bit word changed only by compare-and-swap, so a car is sent only if it is still exactly as the dispatcher saw it. Measured by
      <a href="${esc(t.run_url)}">GitHub Actions</a>, commit
      <a href="https://github.com/CheePheng/Flagdown/commit/${esc(t.commit)}"><code>${esc(t.commit.slice(0, 7))}</code></a>, in Kubernetes
      ${esc(t.kubernetes)} (kind) on a runner with ${esc(machine)}.</p>`;
}
