import "@fontsource-variable/overpass";
import "./style.css";
import type { FromWorker, ToWorker } from "./engine.worker";
import proof from "./generated/proof.json";
import { MapView, parseFrame, parseRoads } from "./map";
import { clock, renderResults, type Proof } from "./results";
import { renderService, type LoadTest } from "./service";

const SPEED = 40; // seconds of city time per real second

interface FleetStats {
  busy: number;
  waiting: number;
  asked: number;
  picked: number;
  gaveUp: number;
  avgWait: number;
  emptyKm: number;
}
interface RideFleet {
  status: number;
  waited: number;
  eta: number;
  cx?: number;
  cy?: number;
  left?: number;
}
interface Stats {
  now: number;
  cars: number;
  fleets: FleetStats[];
  ride: { id: number; x: number; y: number; fleets: RideFleet[] } | null;
}

const $ = <T extends Element = HTMLElement>(s: string) => document.querySelector(s) as T;
const $$ = <T extends Element = HTMLElement>(s: string) => [...document.querySelectorAll(s)] as T[];

const worker = new Worker(new URL("./engine.worker.ts", import.meta.url), { type: "module" });
const send = (m: ToWorker) => worker.postMessage(m);
const map = new MapView($<HTMLCanvasElement>("#map"));

const cond = { rush: true, rain: false, jam: false };
let shown = 0;
document.documentElement.dataset.shown = "0";
let running = true;
let inFlight = true;
let refresh = false;
let pending = 0;
let last = performance.now();
let lastText = 0;
let stats: Stats | null = null;
let lastStatus = "";

worker.onmessage = (e: MessageEvent<FromWorker>) => {
  const m = e.data;
  if (m.t === "roads") {
    map.setRoads(parseRoads(m.buf));
    return;
  }
  if (m.t === "error") {
    $("#loading").textContent = "The engine could not start in this browser.";
    return;
  }
  map.frame = parseFrame(m.buf);
  stats = JSON.parse(m.stats) as Stats;
  inFlight = false;
  $("#loading").hidden = true;
  document.documentElement.dataset.ready = "1";
  const r = stats.ride;
  if (r) {
    const f = r.fleets[shown];
    map.ride = { x: r.x, y: r.y, car: f.status === 1 && f.cx !== undefined ? { x: f.cx, y: f.cy! } : undefined };
  }
};
worker.onerror = () => ($("#loading").textContent = "The engine could not start in this browser.");

// The engine opens on a city saved an hour and a half into rush hour.
send({ t: "start", ...cond });

function loop(now: number) {
  const dt = Math.min(now - last, 100);
  last = now;
  if (running) pending += dt * SPEED;
  if (!inFlight && (pending >= 250 || refresh)) {
    send({ t: "tick", ms: pending, fleet: shown });
    pending = 0;
    refresh = false;
    inFlight = true;
  }
  map.draw(now);
  if (stats && now - lastText > 250) {
    lastText = now;
    render(stats);
  }
  requestAnimationFrame(loop);
}
requestAnimationFrame(loop);

function render(s: Stats) {
  s.fleets.forEach((f, k) => {
    const done = f.picked + f.gaveUp;
    $(`[data-f="${k}"][data-m="wait"]`).textContent = f.picked ? clock(f.avgWait) : "–";
    $(`[data-f="${k}"][data-m="gave"]`).textContent = done ? `${Math.round((100 * f.gaveUp) / done)}%` : "–";
    $(`[data-f="${k}"][data-m="empty"]`).textContent = f.picked ? `${f.emptyKm.toFixed(1)} km` : "–";
  });
  const busy = Math.round((100 * s.fleets[0].busy) / s.cars);
  const gap = s.fleets[0].avgWait - s.fleets[1].avgWait;
  $("#hint").textContent =
    busy < 80
      ? cond.rush || cond.rain
        ? `${busy}% of cars are busy and the city is filling up. The gap opens as cars run short.`
        : `${busy}% of cars are busy, so there are plenty free and both ways send much the same cars. Turn on rush hour or rain.`
      : gap >= 5
        ? `${busy}% of cars are busy. Matching together is getting people picked up ${clock(gap)} sooner on average.`
        : `${busy}% of cars are busy. The gap builds over about an hour of city time, a minute and a half here.`;

  const r = s.ride;
  $("#ride").hidden = !r;
  if (!r) return;
  const lines = r.fleets.map(rideLine);
  lines.forEach((t, k) => ($(`#ride-${k}`).textContent = t));
  const status = r.fleets.map((f) => f.status).join();
  if (status !== lastStatus) {
    lastStatus = status;
    $("#ride-live").textContent = `Your ride. Nearest car: ${lines[0]}. Match together: ${lines[1]}.`;
  }
}

function rideLine(f: RideFleet) {
  switch (f.status) {
    case 0:
      return `Looking for a car, ${clock(f.waited)}`;
    case 1:
      return `Car on its way, about ${Math.max(1, Math.round((f.left ?? f.eta) / 60))} min`;
    case 4:
      return `No car came; gave up after ${clock(f.waited)}`;
    default:
      return `Picked up after ${clock(f.waited)}`;
  }
}

function call(x: number, y: number) {
  send({ t: "call", x, y });
  lastStatus = "";
  refresh = true;
}

map.onTap = call;
map.onZoom = (zoomed) => ($("#reset").hidden = !zoomed);

// The engine's map projection: metres east and north of 1.41° N, 103.82° E.
const at = (lat: number, lon: number) => [(lon - 103.82) * 111320 * Math.cos((1.41 * Math.PI) / 180), (lat - 1.41) * 110574];
// Busy corners for "Call a ride for me".
const corners = [
  at(1.304, 103.8318), // Orchard Road
  at(1.284, 103.8515), // Raffles Place
  at(1.4625, 103.7645), // Johor Bahru city centre
  at(1.353, 103.945), // Tampines
  at(1.3331, 103.742), // Jurong East
  at(1.502, 103.7775), // Southkey
];
$("#call-random").addEventListener("click", () => {
  const [x, y] = corners[Math.floor(Math.random() * corners.length)];
  call(x, y);
});

for (const way of $$<HTMLButtonElement>(".way")) {
  way.addEventListener("click", () => {
    shown = Number(way.dataset.fleet);
    for (const w of $$(".way")) w.setAttribute("aria-pressed", String(w === way));
    document.documentElement.dataset.shown = String(shown);
    refresh = true;
  });
}

for (const chip of $$<HTMLButtonElement>(".chip")) {
  chip.addEventListener("click", () => {
    const key = chip.dataset.cond as keyof typeof cond;
    cond[key] = !cond[key];
    chip.setAttribute("aria-pressed", String(cond[key]));
    send({ t: "cond", ...cond });
    map.setJam(cond.jam);
  });
}

$("#pause").addEventListener("click", () => {
  running = !running;
  $("#pause").textContent = running ? "Pause" : "Play";
  $("#pause").setAttribute("aria-pressed", String(!running));
});
$("#zoom-in").addEventListener("click", () => map.zoomBy(1.8));
$("#zoom-out").addEventListener("click", () => map.zoomBy(1 / 1.8));
$("#reset").addEventListener("click", () => map.reset());

const p = proof as unknown as Proof;
if (p.scenarios?.length) {
  renderResults($("#results"), p);
  $("#junctions").textContent = p.junctions.toLocaleString("en-GB");
} else {
  $("#results").hidden = true;
}

// The service's load test, when CI has published one (there is none before the first run).
const [loadtest] = Object.values(import.meta.glob<LoadTest>("./generated/loadtest.json", { eager: true, import: "default" }));
if (loadtest?.nearest && loadtest.together) {
  renderService($("#service"), loadtest);
} else {
  $("#service").hidden = true;
}
