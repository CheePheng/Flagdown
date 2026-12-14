// Renders the test results that CI measured (proof.json from cmd/proof).

interface Summary {
  mean: number;
  lo: number;
  hi: number;
}
interface Fleet {
  avg_wait_sec: Summary;
  gave_up_share: Summary;
  empty_km_per_pickup: Summary;
}
interface Scenario {
  key: string;
  title: string;
  nearest: Fleet;
  together: Fleet;
  wait_change_pct: Summary;
  empty_km_change_pct: Summary;
  together_shorter_wait_runs: number;
  runs: number;
  cars_busy_share: number;
}
export interface Proof {
  generated: string;
  commit?: string;
  run_url?: string;
  runs: number;
  minutes: number;
  warm_up_minutes: number;
  cars_per_fleet: number;
  junctions: number;
  scenarios: Scenario[];
}

export const clock = (sec: number) => {
  const s = Math.max(0, Math.round(sec));
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
};
const pct = (x: number, digits = 1) => `${(x * 100).toFixed(digits)}%`;
const signed = (x: number) => (x > 0 ? "+" : x < 0 ? "−" : "") + Math.abs(x).toFixed(1) + "%";
const esc = (s: string) => s.replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" })[c]!);

export function renderResults(el: HTMLElement, p: Proof) {
  const rush = p.scenarios.find((s) => s.key === "rush");
  const ordinary = p.scenarios.find((s) => s.key === "ordinary");
  const when = new Date(p.generated).toLocaleDateString("en-GB", { day: "numeric", month: "long", year: "numeric" });
  const rows = p.scenarios
    .map(
      (s) => `<tr>
        <th scope="row">${esc(s.title)}<span>${Math.round(s.cars_busy_share * 100)}% of cars busy</span></th>
        <td data-label="Average wait, nearest car">${clock(s.nearest.avg_wait_sec.mean)}</td>
        <td data-label="Average wait, matched together">${clock(s.together.avg_wait_sec.mean)}</td>
        <td data-label="Change" class="${s.wait_change_pct.hi < 0 ? "good" : ""}">${signed(s.wait_change_pct.mean)}</td>
        <td data-label="Gave up waiting">${pct(s.nearest.gave_up_share.mean)} → ${pct(s.together.gave_up_share.mean)}</td>
        <td data-label="Driven empty per pickup">${s.nearest.empty_km_per_pickup.mean.toFixed(2)} → ${s.together.empty_km_per_pickup.mean.toFixed(2)} km</td>
        <td data-label="Together was faster">${s.together_shorter_wait_runs} of ${s.runs}</td>
      </tr>`,
    )
    .join("");
  const source = p.run_url
    ? `Measured by <a href="${esc(p.run_url)}">GitHub Actions</a> on ${when}${p.commit ? `, commit <a href="https://github.com/CheePheng/Flagdown/commit/${esc(p.commit)}"><code>${esc(p.commit.slice(0, 7))}</code></a>` : ""}.`
    : `Measured on the author's computer on ${when}; GitHub Actions remeasures it on every change.`;
  el.innerHTML = `
    <h2>Test results</h2>
    <p class="lead">${
      rush
        ? `Across ${rush.runs} simulated rush hours, matching together cut the average wait by <strong>${Math.abs(rush.wait_change_pct.mean).toFixed(0)}%</strong> and the distance cars drove empty by ${Math.abs(rush.empty_km_change_pct.mean).toFixed(0)}%.${
            ordinary
              ? ` In an ordinary hour, with plenty of free cars, the two ways come within ${Math.max(1, Math.ceil(Math.abs(ordinary.wait_change_pct.mean)))}% of each other.`
              : ""
          }`
        : ""
    }</p>
    <div class="table">
      <table>
        <thead><tr>
          <th scope="col">Each hour, ${p.runs} times</th>
          <th scope="col">Average wait, nearest car</th>
          <th scope="col">Average wait, matched together</th>
          <th scope="col">Change</th>
          <th scope="col">Gave up waiting</th>
          <th scope="col">Driven empty per pickup</th>
          <th scope="col">Together was faster</th>
        </tr></thead>
        <tbody>${rows}</tbody>
      </table>
    </div>
    <p class="source">Each run measures ${p.minutes} minutes, after ${p.warm_up_minutes} minutes for the city to settle, with ${p.cars_per_fleet} cars in each fleet and a different random seed. The change column is the average across runs; its 95% range is in <a href="https://github.com/CheePheng/Flagdown/blob/proof/proof.json">the full report</a>. ${source}</p>`;
}
