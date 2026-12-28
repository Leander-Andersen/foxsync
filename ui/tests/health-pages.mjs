// Browser test of the health check. Driven by agent/scripts/e2e-health.sh (computer A runs the background sync and the
// local page; computer B runs nothing, so it cannot say how it is). The program that is removed is the scenario's copy.
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { chromium } from "playwright";
import { launch } from "./launch.mjs";

const E = process.env;
const need = (k) => E[k] ?? (console.error("missing env " + k), process.exit(2));
const LOCAL = need("GUI_LOCAL_URL"), REMOTE = need("GUI_REMOTE_URL"), SERVER = need("GUI_SERVER"), FS = need("GUI_FS"), HOMEA = need("GUI_HOMEA"), SHOTS = need("GUI_SHOTS"), WORKER = need("GUI_WORKER_SH");

let fail = 0;
async function step(name, fn) {
  try {
    if ((await fn()) === false) throw new Error("not true");
    console.log("  PASS: " + name);
  } catch (e) {
    fail++;
    console.log("  FAIL: " + name + " -- " + String(e.message ?? e).split("\n").slice(0, 4).join(" | "));
  }
}
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
async function until(fn, ms = 60_000, what = String(fn), seen = async () => "") {
  const end = Date.now() + ms;
  for (;;) {
    const v = await fn().catch(() => false);
    if (v) return v;
    if (Date.now() > end) throw new Error(`never: ${what} | ${(await seen().catch(() => "")).replace(/\n+/g, " / ").slice(0, 600)}`);
    await sleep(500);
  }
}
const cli = (args) => {
  try {
    return execFileSync(FS, args, { env: { ...process.env, FOXSYNC_HOME: HOMEA }, encoding: "utf8", timeout: 60_000 });
  } catch (e) {
    return String(e.stdout ?? "") + String(e.stderr ?? "");
  }
};
const devices = async () => (await (await fetch(SERVER + "/app/api/devices")).json()).devices;
const codesOf = async (name) => ((await devices()).find((d) => d.name === name)?.health?.codes ?? []).map((c) => c.code);
const daemonPid = () => Number(fs.readFileSync(path.join(HOMEA, ".local/share/foxsync/daemon.pid"), "utf8").trim());

function findChromium() {
  if (E.PLAYWRIGHT_CHROMIUM) return E.PLAYWRIGHT_CHROMIUM;
  const base = path.join(os.homedir(), ".cache", "ms-playwright");
  const d = fs.readdirSync(base).filter((x) => /^chromium_headless_shell-\d+$/.test(x)).sort((a, b) => parseInt(b.split("-")[1]) - parseInt(a.split("-")[1]))[0];
  return path.join(base, d, "chrome-headless-shell-linux64", "chrome-headless-shell");
}
const browser = await chromium.launch({ executablePath: findChromium() });
const errors = [];
async function open(url) {
  const p = await (await browser.newContext({ viewport: { width: 1280, height: 800 } })).newPage();
  p.on("pageerror", (e) => errors.push(String(e)));
  await p.goto(url);
  return p;
}
const go = (p, hash) => p.evaluate((h) => (location.hash = h), hash);
async function shot(p, name) {
  for (const width of [1280, 360]) {
    await p.setViewportSize({ width, height: 800 });
    await sleep(300);
    await p.screenshot({ path: path.join(SHOTS, `${name}-${width}.png`), fullPage: true });
    const over = await p.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
    const big = await p.evaluate(() => [...document.querySelectorAll("svg")].map((s) => s.getBoundingClientRect()).filter((b) => b.width > 40 || b.height > 40).length);
    if (big) throw new Error(`${name} has ${big} icon(s) larger than 40px at ${width}`);
    if (over > 0) throw new Error(`${name} is ${over}px too wide at ${width}`);
  }
  await p.setViewportSize({ width: 1280, height: 800 });
}
const text = (p, id) => p.getByTestId(id).first().innerText({ timeout: 2000 });
const body = (p) => p.locator("body").innerText();

const local = await open(await launch(LOCAL));
const web = await open(REMOTE);

await step("local page: one line when all is well", async () => {
  await local.getByTestId("health-ok").waitFor({ timeout: 30_000 });
  await shot(local, "local-ok");
});
await step("website: A works; B cannot tell and is not shown as fine", async () => {
  await until(async () => (await devices()).find((d) => d.name === "machine-A")?.health);
  await go(web, "#/devices");
  await web.reload();
  if (!(await until(async () => /Working/.test(await body(web))))) return false;
  const t = await body(web);
  await shot(web, "web-computers");
  return /Does not report its state yet: update it/.test(t);
});

await step("stopped background sync: status, local page, server and website say it", async () => {
  process.kill(daemonPid(), "SIGTERM");
  const st = cli(["status"]);
  if (!/Background sync is not running/.test(st)) throw new Error("status: " + st.replace(/\n/g, " / "));
  await local.reload();
  await until(async () => /Background sync is not running/.test(await body(local)), 60_000, "local page", () => body(local));
  if (!(await until(async () => (await codesOf("machine-A")).includes("sync_stopped")))) return false;
  await web.reload();
  await until(async () => /Needs attention/.test(await body(web)) && /Background sync is not running/.test(await body(web)), 60_000, "web computers", () => body(web));
});

await step("a removed program file: said with the antivirus advice", async () => {
  fs.renameSync(FS, FS + ".taken");
  await local.reload();
  if (!(await until(async () => /The program file foxsync is missing\. An antivirus program probably removed it/.test(await text(local, "health"))))) return false;
  if (!/tell your administrator/.test(await text(local, "health"))) return false;
  await shot(local, "local-removed");
  if (!(await until(async () => (await codesOf("machine-A")).includes("program_missing")))) return false;
  await web.reload();
  if (!(await until(async () => /A foxsync program file is missing/.test(await body(web))))) return false;
  await shot(web, "web-computers-attention");
  const d = (await devices()).find((x) => x.name === "machine-A");
  await go(web, "#/devices/" + d.id);
  await web.getByTestId("computer-problems").waitFor({ timeout: 10_000 });
  await shot(web, "web-computer");
  await go(web, "#/admin/devices");
  if (!(await until(async () => /Needs attention/.test(await body(web)), 20_000))) return false;
  await shot(web, "web-admin-computers");
  await go(web, "#/");
  if (!(await until(async () => /machine-A needs attention/.test(await body(web)), 20_000))) return false;
  await shot(web, "web-profiles");
});

await step("Repair in Settings puts the program back and starts the background sync", async () => {
  await go(local, "#/settings");
  await local.getByTestId("health").waitFor({ timeout: 30_000 });
  const b = local.getByTestId("repair").first();
  await b.scrollIntoViewIfNeeded();
  await shot(local, "local-settings-broken");
  await b.click();
  if (!(await until(async () => fs.existsSync(FS), 60_000))) return false;
  await local.getByTestId("health-ok").waitFor({ timeout: 60_000 });
  await shot(local, "local-settings-ok");
  if (!(await until(async () => (await codesOf("machine-A")).length === 0))) return false;
  return /foxsync on this computer works\./.test(cli(["status"]));
});

await step("website: a clear line when the server cannot be reached, and it recovers by itself", async () => {
  await go(web, "#/devices");
  await web.reload();
  await until(async () => /machine-A/.test(await body(web)));
  execFileSync("bash", [WORKER, "stop"], { stdio: "ignore" });
  await web.getByTestId("unreachable").waitFor({ timeout: 60_000 });
  const t = await body(web);
  if (!/The foxsync server cannot be reached/.test(t) || /\bWorking\b/.test(t)) throw new Error(t.slice(0, 300));
  await shot(web, "web-server-gone");
  execFileSync("bash", [WORKER, "resume"], { stdio: "ignore" });
  await web.getByTestId("unreachable").waitFor({ state: "detached", timeout: 90_000 });
});

await step("no script errors", async () => {
  if (errors.length) throw new Error(errors.join("; "));
});
await browser.close();
process.exit(fail ? 1 : 0);
