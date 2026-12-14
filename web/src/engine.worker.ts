// Runs the Go engine (WebAssembly) off the main thread and answers the page.
import "./generated/wasm_exec.js";
import wasmUrl from "./generated/engine.wasm?url";

interface Engine {
  roads(): Uint8Array;
  start(): string | null; // an error message, or null
  conditions(rush: boolean, rain: boolean, jam: boolean): void;
  advance(ms: number): void;
  call(x: number, y: number): number;
  frame(fleet: number): Uint8Array;
  stats(): string;
}

export type ToWorker =
  | { t: "start"; rush: boolean; rain: boolean; jam: boolean }
  | { t: "tick"; ms: number; fleet: number }
  | { t: "cond"; rush: boolean; rain: boolean; jam: boolean }
  | { t: "call"; x: number; y: number };

export type FromWorker =
  | { t: "roads"; buf: ArrayBuffer }
  | { t: "frame"; buf: ArrayBuffer; stats: string }
  | { t: "error"; message: string };

const scope = self as unknown as {
  postMessage(m: FromWorker, transfer?: Transferable[]): void;
  onmessage: ((e: MessageEvent<ToWorker>) => void) | null;
};
const g = globalThis as unknown as { Go: new () => { importObject: WebAssembly.Imports; run(i: WebAssembly.Instance): Promise<void> }; flagdown: Engine; flagdownReady: () => void };

const ready = (async () => {
  const go = new g.Go();
  const started = new Promise<void>((resolve) => (g.flagdownReady = resolve));
  let instance: WebAssembly.Instance;
  try {
    instance = (await WebAssembly.instantiateStreaming(fetch(wasmUrl), go.importObject)).instance;
  } catch {
    const bytes = await (await fetch(wasmUrl)).arrayBuffer();
    instance = (await WebAssembly.instantiate(bytes, go.importObject)).instance;
  }
  void go.run(instance);
  await started;
  return g.flagdown;
})();

let roadsSent = false;
let fleet = 0;

function sendFrame(e: Engine) {
  const f = e.frame(fleet);
  scope.postMessage({ t: "frame", buf: f.buffer as ArrayBuffer, stats: e.stats() }, [f.buffer]);
}

scope.onmessage = async (ev) => {
  let e: Engine;
  try {
    e = await ready;
  } catch (err) {
    scope.postMessage({ t: "error", message: String(err) });
    return;
  }
  const m = ev.data;
  switch (m.t) {
    case "start": {
      const err = e.start();
      if (err) {
        scope.postMessage({ t: "error", message: err });
        return;
      }
      e.conditions(m.rush, m.rain, m.jam);
      if (!roadsSent) {
        const r = e.roads();
        scope.postMessage({ t: "roads", buf: r.buffer as ArrayBuffer }, [r.buffer]);
        roadsSent = true;
      }
      sendFrame(e);
      break;
    }
    case "tick":
      fleet = m.fleet;
      e.advance(m.ms);
      sendFrame(e);
      break;
    case "cond":
      e.conditions(m.rush, m.rain, m.jam);
      break;
    case "call":
      e.call(m.x, m.y);
      break;
  }
};
