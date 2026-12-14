// Draws the city: roads once into a cached layer, then cars and riders each frame.
// Positions arrive in metres east and north of the map's centre.

export interface Roads {
  count: number;
  flags: Uint8Array; // class in the low 3 bits, 8 border crossing, 16 near a crossing
  starts: Uint32Array;
  pts: Float32Array;
  minX: number;
  minY: number;
  maxX: number;
  maxY: number;
  crossings: { x: number; y: number }[];
}

export function parseRoads(buf: ArrayBuffer): Roads {
  const dv = new DataView(buf);
  const count = dv.getUint32(0, true);
  const points = dv.getUint32(4, true);
  let off = 8;
  const flags = new Uint8Array(buf, off, count);
  off = (off + count + 3) & ~3;
  const starts = new Uint32Array(buf, off, count + 1);
  off += 4 * (count + 1);
  const pts = new Float32Array(buf, off, points * 2);
  let minX = Infinity, minY = Infinity, maxX = -Infinity, maxY = -Infinity;
  for (let i = 0; i < pts.length; i += 2) {
    minX = Math.min(minX, pts[i]); maxX = Math.max(maxX, pts[i]);
    minY = Math.min(minY, pts[i + 1]); maxY = Math.max(maxY, pts[i + 1]);
  }
  const crossings: { x: number; y: number }[] = [];
  for (let i = 0; i < count; i++) {
    if (flags[i] & 8) {
      const a = starts[i], b = starts[i + 1], m = (a + b) >> 1;
      crossings.push({ x: pts[2 * m], y: pts[2 * m + 1] });
    }
  }
  return { count, flags, starts, pts, minX, minY, maxX, maxY, crossings };
}

export interface Frame {
  cars: number;
  waiting: number;
  data: Float32Array; // per car: x, y, state, pickup x, pickup y; then per waiting rider: x, y, seconds
}

export function parseFrame(buf: ArrayBuffer): Frame {
  const dv = new DataView(buf);
  const cars = dv.getUint32(0, true);
  const waiting = dv.getUint32(4, true);
  return { cars, waiting, data: new Float32Array(buf, 8, cars * 5 + waiting * 3) };
}

export interface RidePin {
  x: number;
  y: number;
  car?: { x: number; y: number };
}

interface View {
  cx: number;
  cy: number;
  s: number; // CSS pixels per metre
}

const BG = "#0b1113";
// Drawing order and look of each class: tertiary first, expressways on top.
const ROAD_ORDER = [4, 3, 5, 2, 1, 0];
const ROAD_STYLE: Record<number, [string, number]> = {
  0: ["#4d6d72", 1.5],
  1: ["#3c575b", 1.25],
  2: ["#30474b", 1.0],
  3: ["#273a3e", 0.85],
  4: ["#1f2f33", 0.7],
  5: ["#2c4246", 0.8],
};
const NEAR_JAM = "#c8453a";

const CITY_LABELS = [
  { text: "Johor Bahru", x: -9300, y: 11800 },
  { text: "Singapore", x: -2200, y: -6000 },
];

export class MapView {
  private ctx: CanvasRenderingContext2D;
  private layer = document.createElement("canvas");
  private layerView: View | null = null;
  private roads?: Roads;
  private byClass: number[][] = [];
  private home: View = { cx: 0, cy: 0, s: 1 };
  private view: View = { cx: 0, cy: 0, s: 1 };
  private w = 0;
  private h = 0;
  private dpr = 1;
  private settle = 0;
  private pointers = new Map<number, { x: number; y: number }>();
  private down: { x: number; y: number; t: number; moved: boolean } | null = null;
  private pinch: { d: number; s: number } | null = null;

  frame?: Frame;
  ride?: RidePin;
  jam = false;
  onTap?: (x: number, y: number) => void;
  onZoom?: (zoomed: boolean) => void;

  constructor(private canvas: HTMLCanvasElement) {
    this.ctx = canvas.getContext("2d", { alpha: false })!;
    new ResizeObserver(() => this.resize()).observe(canvas);
    canvas.addEventListener("pointerdown", (e) => this.pointerDown(e));
    canvas.addEventListener("pointermove", (e) => this.pointerMove(e));
    canvas.addEventListener("pointerup", (e) => this.pointerUp(e));
    canvas.addEventListener("pointercancel", (e) => this.pointerEnd(e));
    canvas.addEventListener("wheel", (e) => this.wheel(e), { passive: false });
  }

  setRoads(r: Roads) {
    this.roads = r;
    this.byClass = [[], [], [], [], [], []];
    for (let i = 0; i < r.count; i++) this.byClass[r.flags[i] & 7].push(i);
    this.resize();
  }

  setJam(on: boolean) {
    if (this.jam !== on) {
      this.jam = on;
      this.layerView = null;
    }
  }

  get zoomed() {
    return this.view.s > this.home.s * 1.02;
  }

  zoomBy(f: number, px = this.w / 2, py = this.h / 2) {
    const [wx, wy] = this.toWorld(px, py);
    const s = Math.min(Math.max(this.view.s * f, this.home.s), this.home.s * 24);
    this.view = { s, cx: wx - (px - this.w / 2) / s, cy: wy + (py - this.h / 2) / s };
    this.clamp();
    this.changed();
  }

  reset() {
    this.view = { ...this.home };
    this.changed();
  }

  private changed() {
    this.settle = performance.now();
    this.canvas.style.touchAction = this.zoomed ? "none" : "pan-y";
    this.onZoom?.(this.zoomed);
  }

  private clamp() {
    const r = this.roads;
    if (!r) return;
    this.view.cx = Math.min(Math.max(this.view.cx, r.minX), r.maxX);
    this.view.cy = Math.min(Math.max(this.view.cy, r.minY), r.maxY);
  }

  private resize() {
    const rect = this.canvas.getBoundingClientRect();
    if (!rect.width || !this.roads) return;
    const wasZoomed = this.zoomed;
    const ratio = this.view.s / this.home.s;
    this.dpr = Math.min(window.devicePixelRatio || 1, 2);
    this.w = rect.width;
    this.h = rect.height;
    this.canvas.width = Math.round(this.w * this.dpr);
    this.canvas.height = Math.round(this.h * this.dpr);
    this.layer.width = this.canvas.width;
    this.layer.height = this.canvas.height;
    const r = this.roads;
    const s = Math.min(this.w / (r.maxX - r.minX), this.h / (r.maxY - r.minY)) * 0.97;
    this.home = { cx: (r.minX + r.maxX) / 2, cy: (r.minY + r.maxY) / 2, s };
    if (wasZoomed) this.view.s = s * ratio;
    else this.view = { ...this.home };
    this.layerView = null;
    this.canvas.style.touchAction = this.zoomed ? "none" : "pan-y";
  }

  toWorld(px: number, py: number): [number, number] {
    const v = this.view;
    return [v.cx + (px - this.w / 2) / v.s, v.cy - (py - this.h / 2) / v.s];
  }

  private sx(x: number) {
    return this.w / 2 + (x - this.view.cx) * this.view.s;
  }

  private sy(y: number) {
    return this.h / 2 - (y - this.view.cy) * this.view.s;
  }

  private zoomFactor() {
    return Math.min(Math.max(Math.sqrt(this.view.s / this.home.s), 1), 3.2);
  }

  private drawLayer() {
    const r = this.roads!;
    const c = this.layer.getContext("2d", { alpha: false })!;
    c.setTransform(this.dpr, 0, 0, this.dpr, 0, 0);
    c.fillStyle = BG;
    c.fillRect(0, 0, this.w, this.h);
    c.lineCap = "round";
    c.lineJoin = "round";
    const zf = this.zoomFactor();
    const path = (ids: number[]) => {
      c.beginPath();
      for (const i of ids) {
        const a = r.starts[i], b = r.starts[i + 1];
        c.moveTo(this.sx(r.pts[2 * a]), this.sy(r.pts[2 * a + 1]));
        for (let k = a + 1; k < b; k++) c.lineTo(this.sx(r.pts[2 * k]), this.sy(r.pts[2 * k + 1]));
      }
      c.stroke();
    };
    for (const cls of ROAD_ORDER) {
      const [color, width] = ROAD_STYLE[cls];
      c.strokeStyle = color;
      c.lineWidth = width * zf;
      path(this.byClass[cls]);
    }
    if (this.jam) {
      c.strokeStyle = NEAR_JAM;
      c.lineWidth = 1.6 * zf;
      const near: number[] = [];
      for (let i = 0; i < r.count; i++) if (r.flags[i] & 16) near.push(i);
      path(near);
    }
    c.font = `600 ${Math.round(12 + 2 * zf)}px "Overpass Variable", system-ui, sans-serif`;
    c.textAlign = "center";
    c.lineWidth = 4;
    c.strokeStyle = BG;
    c.fillStyle = "#8fa6a2";
    for (const l of CITY_LABELS) {
      c.strokeText(l.text, this.sx(l.x), this.sy(l.y));
      c.fillText(l.text, this.sx(l.x), this.sy(l.y));
    }
    if (this.jam || this.zoomed) {
      c.font = `600 ${Math.round(10 + 2 * zf)}px "Overpass Variable", system-ui, sans-serif`;
      c.fillStyle = this.jam ? "#ff8a7a" : "#8fa6a2";
      const sorted = [...r.crossings].sort((a, b) => a.x - b.x);
      const names = [
        { text: "Second Link", p: sorted[0] },
        { text: "Causeway", p: sorted[sorted.length - 1] },
      ];
      for (const n of names) {
        if (!n.p) continue;
        c.strokeText(n.text, this.sx(n.p.x) + 34, this.sy(n.p.y) + 4);
        c.fillText(n.text, this.sx(n.p.x) + 34, this.sy(n.p.y) + 4);
      }
    }
    this.layerView = { ...this.view };
  }

  draw(now: number) {
    if (!this.roads || !this.w) return;
    const ctx = this.ctx;
    const same = this.layerView && this.layerView.s === this.view.s && this.layerView.cx === this.view.cx && this.layerView.cy === this.view.cy;
    if (!this.layerView || (!same && now - this.settle > 140)) this.drawLayer();
    ctx.setTransform(this.dpr, 0, 0, this.dpr, 0, 0);
    ctx.fillStyle = BG;
    ctx.fillRect(0, 0, this.w, this.h);
    const lv = this.layerView!;
    const k = this.view.s / lv.s;
    const dx = this.w / 2 - (this.w / 2) * k + (lv.cx - this.view.cx) * this.view.s;
    const dy = this.h / 2 - (this.h / 2) * k - (lv.cy - this.view.cy) * this.view.s;
    ctx.drawImage(this.layer, dx, dy, this.w * k, this.h * k);

    const f = this.frame;
    if (!f) return;
    const d = f.data;
    const zf = this.zoomFactor();
    const r = 1.55 * zf;
    const dot = (state: number, color: string) => {
      ctx.fillStyle = color;
      ctx.beginPath();
      for (let i = 0; i < f.cars; i++) {
        const st = d[5 * i + 2];
        if (state === 2 ? st >= 2 : st === state) {
          const x = this.sx(d[5 * i]), y = this.sy(d[5 * i + 1]);
          ctx.moveTo(x + r, y);
          ctx.arc(x, y, r, 0, Math.PI * 2);
        }
      }
      ctx.fill();
    };
    // Lines from cars to the riders they are heading for: short lines are good matching.
    ctx.strokeStyle = "rgba(246, 183, 60, 0.42)";
    ctx.lineWidth = Math.max(1, 0.8 * zf);
    ctx.beginPath();
    for (let i = 0; i < f.cars; i++) {
      if (d[5 * i + 2] === 1 && !Number.isNaN(d[5 * i + 3])) {
        ctx.moveTo(this.sx(d[5 * i]), this.sy(d[5 * i + 1]));
        ctx.lineTo(this.sx(d[5 * i + 3]), this.sy(d[5 * i + 4]));
      }
    }
    ctx.stroke();
    dot(0, "rgba(201, 214, 210, 0.62)");
    dot(2, "#3fd19b");
    dot(1, "#f6b73c");
    // Riders waiting for a car.
    const base = 5 * f.cars;
    ctx.fillStyle = "rgba(255, 106, 85, 0.22)";
    ctx.beginPath();
    for (let i = 0; i < f.waiting; i++) {
      const x = this.sx(d[base + 3 * i]), y = this.sy(d[base + 3 * i + 1]);
      ctx.moveTo(x + r * 2.6, y);
      ctx.arc(x, y, r * 2.6, 0, Math.PI * 2);
    }
    ctx.fill();
    ctx.fillStyle = "#ff6a55";
    ctx.beginPath();
    for (let i = 0; i < f.waiting; i++) {
      const x = this.sx(d[base + 3 * i]), y = this.sy(d[base + 3 * i + 1]);
      ctx.moveTo(x + r * 1.15, y);
      ctx.arc(x, y, r * 1.15, 0, Math.PI * 2);
    }
    ctx.fill();

    const ride = this.ride;
    if (ride) {
      const x = this.sx(ride.x), y = this.sy(ride.y);
      if (ride.car) {
        ctx.strokeStyle = "#ffe14d";
        ctx.lineWidth = 2;
        ctx.beginPath();
        ctx.moveTo(this.sx(ride.car.x), this.sy(ride.car.y));
        ctx.lineTo(x, y);
        ctx.stroke();
        ctx.fillStyle = "#ffe14d";
        ctx.beginPath();
        ctx.arc(this.sx(ride.car.x), this.sy(ride.car.y), r * 1.9, 0, Math.PI * 2);
        ctx.fill();
      }
      ctx.lineWidth = 2.5;
      ctx.strokeStyle = "#ffe14d";
      ctx.beginPath();
      ctx.arc(x, y, 9, 0, Math.PI * 2);
      ctx.stroke();
      ctx.fillStyle = "#ffe14d";
      ctx.beginPath();
      ctx.arc(x, y, 3.5, 0, Math.PI * 2);
      ctx.fill();
      ctx.font = `700 13px "Overpass Variable", system-ui, sans-serif`;
      ctx.textAlign = "left";
      ctx.lineWidth = 4;
      ctx.strokeStyle = BG;
      ctx.strokeText("You", x + 13, y + 4);
      ctx.fillText("You", x + 13, y + 4);
    }
  }

  private local(e: PointerEvent | WheelEvent) {
    const rect = this.canvas.getBoundingClientRect();
    return { x: e.clientX - rect.left, y: e.clientY - rect.top };
  }

  private pointerDown(e: PointerEvent) {
    this.canvas.setPointerCapture(e.pointerId);
    const p = this.local(e);
    this.pointers.set(e.pointerId, p);
    if (this.pointers.size === 1) this.down = { ...p, t: performance.now(), moved: false };
    if (this.pointers.size === 2) {
      const [a, b] = [...this.pointers.values()];
      this.pinch = { d: Math.hypot(a.x - b.x, a.y - b.y), s: this.view.s };
      if (this.down) this.down.moved = true;
    }
  }

  private pointerMove(e: PointerEvent) {
    const prev = this.pointers.get(e.pointerId);
    if (!prev) return;
    const p = this.local(e);
    this.pointers.set(e.pointerId, p);
    if (this.pointers.size === 2 && this.pinch) {
      const [a, b] = [...this.pointers.values()];
      const d = Math.hypot(a.x - b.x, a.y - b.y);
      const target = (this.pinch.s * d) / this.pinch.d;
      this.zoomBy(target / this.view.s, (a.x + b.x) / 2, (a.y + b.y) / 2);
      return;
    }
    if (!this.down) return;
    if (!this.down.moved && Math.hypot(p.x - this.down.x, p.y - this.down.y) > 6) this.down.moved = true;
    if (this.down.moved && this.zoomed) {
      this.view.cx -= (p.x - prev.x) / this.view.s;
      this.view.cy += (p.y - prev.y) / this.view.s;
      this.clamp();
      this.changed();
    }
  }

  private pointerUp(e: PointerEvent) {
    const d = this.down;
    if (this.pointers.size === 1 && d && !d.moved && performance.now() - d.t < 700) {
      const [x, y] = this.toWorld(d.x, d.y);
      this.onTap?.(x, y);
    }
    this.pointerEnd(e);
  }

  private pointerEnd(e: PointerEvent) {
    this.pointers.delete(e.pointerId);
    if (this.pointers.size < 2) this.pinch = null;
    if (this.pointers.size === 0) this.down = null;
  }

  private wheel(e: WheelEvent) {
    if (!e.ctrlKey && !e.metaKey) return; // plain scrolling scrolls the page
    e.preventDefault();
    const p = this.local(e);
    this.zoomBy(Math.exp(-e.deltaY * 0.002), p.x, p.y);
  }
}
