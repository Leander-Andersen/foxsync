// What the two tests of Admin, Mail share (mail.mjs, mailapi.mjs).
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { chromium } from "playwright";
import { pic } from "./icons.mjs";

const E = process.env;
export const need = (k) => E[k] ?? (console.error("missing env " + k), process.exit(2));
const SERVER = need("ML_SERVER"), SHOTS = need("ML_SHOTS");
let fail = 0;
const ok = (m) => console.log("  PASS: " + m);
const bad = (m, e) => (fail++, console.log("  FAIL: " + m + (e ? " -- " + String(e.message ?? e).split("\n").slice(0, 6).join(" | ") : "")));
export async function step(name, fn) {
  try {
    const why = await fn();
    if (why) bad(name, why);
    else ok(name);
  } catch (e) {
    bad(name, e);
  }
}
export const expect = (c, m) => {
  if (!c) throw new Error(m);
};

function findChromium() {
  if (E.PLAYWRIGHT_CHROMIUM) return E.PLAYWRIGHT_CHROMIUM;
  const base = path.join(os.homedir(), ".cache", "ms-playwright");
  const dirs = fs.readdirSync(base).filter((d) => /^chromium_headless_shell-\d+$/.test(d)).sort((a, b) => parseInt(b.split("-")[1]) - parseInt(a.split("-")[1]));
  for (const d of dirs) {
    const p = path.join(base, d, "chrome-headless-shell-linux64", "chrome-headless-shell");
    if (fs.existsSync(p)) return p;
  }
  throw new Error("no cached headless Chromium in " + base);
}
/** what only the queue writes, so the test puts it in the local database */
export const sql = (q) =>
  execFileSync(path.join(need("ML_WORKER"), "node_modules/.bin/wrangler"), ["d1", "execute", "DB", "--local", "--persist-to", need("ML_STATE"), "--command", q], {
    cwd: need("ML_WORKER"),
    env: { ...E, WRANGLER_SEND_METRICS: "false" },
    stdio: "pipe",
  });

export const browser = await chromium.launch({ executablePath: findChromium(), args: ["--no-sandbox"] });
const errors = [];
export async function open(width) {
  const ctx = await browser.newContext({ viewport: { width, height: 900 }, extraHTTPHeaders: { "X-Dev-Email": "admin@example.org" } });
  const page = await ctx.newPage();
  page.setDefaultTimeout(20_000);
  page.on("pageerror", (e) => errors.push(String(e)));
  await page.goto(SERVER + "/app/#/admin/mail");
  await page.getByRole("form", { name: "Mail settings" }).waitFor();
  return page;
}
/** a screenshot at the given width (both, without one), and nothing may scroll sideways */
export async function shot(page, name, only) {
  for (const width of only ? [only] : [360, 1280]) {
    await page.setViewportSize({ width, height: 900 });
    await pic(page, { path: path.join(SHOTS, `mail-${name}-${width}.png`), fullPage: true });
    const wide = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
    expect(wide <= 1, `${name} scrolls sideways by ${wide} px at ${width}`);
  }
  await page.setViewportSize({ width: only ?? 1280, height: 900 });
}
export const field = (page, name) => page.getByLabel(name, { exact: false }).first();
export const save = (page) => page.getByRole("button", { name: "Save", exact: true });
export const testButton = (page) => page.getByRole("button", { name: "Send a test mail to me" });

export const api = { server: SERVER };
export async function done() {
  if (errors.length) bad("page errors", errors.join(" | "));
  await browser.close();
  process.exit(fail ? 1 : 0);
}
