// Checks the page in a real browser (the installed Edge or Chrome, through
// playwright-core): the engine starts, the city moves, the controls work, a
// visitor's ride gets a car, and the phone layout holds.
//
//   node web/checks/page.mjs [address] [--shots folder]
import { chromium } from "playwright-core";

const args = process.argv.slice(2);
const shotsAt = args.indexOf("--shots");
const shots = shotsAt >= 0 ? args[shotsAt + 1] : null;
// The address is the first argument that isn't --shots or its folder.
const origin = (args.find((a, i) => !a.startsWith("--") && (shotsAt < 0 || i !== shotsAt + 1)) ?? "http://localhost:4180/").replace(/\/?$/, "/");
console.log(`checking ${origin}`);

let failed = 0;
const ok = (cond, what) => {
  console.log(`${cond ? "ok  " : "FAIL"} ${what}`);
  if (!cond) failed++;
};

async function launch() {
  for (const channel of ["msedge", "chrome"]) {
    try {
      return await chromium.launch({ channel, headless: true });
    } catch {}
  }
  return chromium.launch({ headless: true });
}

const browser = await launch();

async function open(viewport, extra = {}) {
  const page = await browser.newPage({ viewport, ...extra });
  const errors = [];
  page.on("pageerror", (e) => errors.push(String(e)));
  page.on("console", (m) => m.type() === "error" && errors.push(m.text()));
  await page.goto(origin);
  await page.waitForSelector("html[data-ready='1']", { timeout: 30000 });
  return { page, errors };
}

const numbers = (page) => page.$$eval('[data-m="wait"]', (els) => els.map((e) => e.textContent));
const busyPixels = (page) =>
  page.$eval("#map", (c) => {
    const d = c.getContext("2d").getImageData(0, 0, c.width, c.height).data;
    let n = 0;
    for (let i = 0; i < d.length; i += 16) if (d[i] + d[i + 1] + d[i + 2] > 120) n++;
    return n;
  });

// Desktop
{
  const { page, errors } = await open({ width: 1440, height: 900 });
  ok(await page.isHidden("#loading"), "the city starts and the loading cover goes");
  ok((await busyPixels(page)) > 2000, "roads and cars are drawn");
  await page.waitForTimeout(1500);
  const waits = await numbers(page);
  ok(waits.every((t) => /^\d+:\d\d$/.test(t)), `both scoreboards show an average wait (${waits.join(", ")})`);
  ok(/busy/.test(await page.textContent("#hint")), "the hint says how busy the cars are");

  const rows = await page.$$eval("#results tbody tr", (r) => r.length);
  ok(rows === 3, `test results show three kinds of hour (${rows})`);
  if (await page.isVisible("#service")) {
    const service = await page.$$eval("#service tbody tr", (r) => r.map((tr) => [...tr.cells].map((c) => c.textContent.trim())));
    const twice = service.find((r) => /second rider/.test(r[0]));
    ok(service.length === 6 && twice?.slice(1).every((v) => v === "0"), `the service's load test shows, and no car went to a second rider (${twice})`);
  } else {
    ok(true, "no load test from CI here, so the service section is left out");
  }

  // A visitor's ride: tap near the middle of Singapore.
  const box = await page.$eval("#map", (c) => c.getBoundingClientRect().toJSON());
  await page.mouse.click(box.x + box.width * 0.52, box.y + box.height * 0.7);
  await page.waitForSelector("#ride:not([hidden])", { timeout: 5000 });
  ok(true, "tapping the map calls a ride");
  // In a rush hour with nearly every car busy, a rider can give up waiting (the nearest-car fleet
  // loses about one in seven), so either answer counts, as long as at least one way sends a car.
  await page.waitForFunction(() => [0, 1].every((k) => /Picked up|on its way|gave up/.test(document.querySelector(`#ride-${k}`).textContent)), null, { timeout: 30000 });
  const lines = [await page.textContent("#ride-0"), await page.textContent("#ride-1")];
  ok(lines.some((t) => /Picked up|on its way/.test(t)), `both ways answer the visitor's ride, and a car comes (${lines.join(" / ")})`);
  if (shots) await page.screenshot({ path: `${shots}/desktop.png` });

  // Conditions and the fleet switch.
  await page.click('.chip[data-cond="rain"]');
  ok((await page.getAttribute('.chip[data-cond="rain"]', "aria-pressed")) === "true", "rain turns on");
  await page.click('.chip[data-cond="jam"]');
  ok((await page.getAttribute('.chip[data-cond="jam"]', "aria-pressed")) === "true", "the Causeway jam turns on");
  await page.click('.way[data-fleet="1"]');
  ok((await page.getAttribute('.way[data-fleet="1"]', "aria-pressed")) === "true", "the map can show matching together");
  await page.waitForTimeout(800);
  if (shots) await page.screenshot({ path: `${shots}/desktop-together-rain.png` });

  // Pause stops the city; play starts it again.
  await page.click("#pause");
  await page.waitForTimeout(400);
  const a = await page.$eval("#map", (c) => c.toDataURL().length);
  await page.waitForTimeout(700);
  const b = await page.$eval("#map", (c) => c.toDataURL().length);
  ok(a === b, "pause stops the city");
  await page.click("#pause");

  // Zoom in on the Causeway and back.
  await page.click("#zoom-in");
  await page.click("#zoom-in");
  ok(await page.isVisible("#reset"), "zooming in offers the whole map again");
  await page.click("#reset");
  ok(await page.isHidden("#reset"), "back to the whole map");

  ok(errors.length === 0, `no errors in the console${errors.length ? ": " + errors.join(" | ") : ""}`);
  await page.close();
}

// Phone
{
  const { page, errors } = await open({ width: 390, height: 844 }, { isMobile: true, hasTouch: true, deviceScaleFactor: 2 });
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
  ok(overflow <= 0, `nothing spills sideways on a phone (${overflow}px)`);
  const map = await page.$eval(".mapwrap", (m) => m.getBoundingClientRect().toJSON());
  ok(map.width >= 389 && map.height >= 380, `the map fills the width (${Math.round(map.width)}×${Math.round(map.height)})`);
  await page.tap("#map", { position: { x: map.width * 0.55, y: map.height * 0.72 } });
  await page.waitForSelector("#ride:not([hidden])", { timeout: 5000 });
  ok(true, "tapping the map on a phone calls a ride");
  await page.waitForTimeout(1200);
  if (shots) {
    await page.screenshot({ path: `${shots}/phone.png` });
    await page.locator(".controls").screenshot({ path: `${shots}/phone-controls.png` });
    await page.locator("#results").screenshot({ path: `${shots}/phone-results.png` });
  }
  ok(errors.length === 0, `no errors on the phone${errors.length ? ": " + errors.join(" | ") : ""}`);
  await page.close();
}

await browser.close();
console.log(failed ? `${failed} failed` : "all passed");
process.exit(failed ? 1 : 0);
