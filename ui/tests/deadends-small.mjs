// The smaller dead ends. Driven by agent/scripts/e2e-deadends-small.sh. The steps run in order.
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { chromium } from "playwright";
import { launch } from "./launch.mjs";
import { pic } from "./icons.mjs";

const need = (k) => process.env[k] ?? (console.error("missing env " + k), process.exit(2));
const SERVER = need("GUI_SERVER"), SHOTS = need("GUI_SHOTS"), A = need("GUI_A"), C = need("GUI_C");
const HOMEA = need("GUI_HOMEA"), HOMEC = need("GUI_HOMEC"), FS = need("GUI_FS");
const foxsync = (home, ...args) => execFileSync(FS, args, { env: { ...process.env, FOXSYNC_HOME: home }, stdio: ["ignore", "pipe", "pipe"] }).toString();

let pass = 0, fail = 0;
async function step(name, fn) {
  try {
    if ((await fn()) === false) throw new Error("check is false");
    pass++, console.log("  PASS: " + name);
  } catch (e) {
    fail++, console.log("  FAIL: " + name + " -- " + String(e.message ?? e).split("\n").slice(0, 3).join(" | "));
  }
}
const api = async (p, init = {}, who = "dev@localhost") => {
  const r = await fetch(SERVER + p, { ...init, headers: { "X-Dev-Email": who, "Content-Type": "application/json", Origin: SERVER } });
  if (!r.ok) throw new Error(p + ": HTTP " + r.status + " " + (await r.text()));
  return r.json();
};
const account = async (name) => (await api("/app/api/admin/accounts")).accounts.find((a) => a.name === name);

function findChromium() {
  const base = path.join(os.homedir(), ".cache", "ms-playwright");
  for (const d of fs.readdirSync(base).filter((d) => d.startsWith("chromium")).sort().reverse())
    for (const p of ["chrome-headless-shell-linux64/chrome-headless-shell", "chrome-linux64/chrome"]) if (fs.existsSync(path.join(base, d, p))) return path.join(base, d, p);
  throw new Error("no cached Chromium in " + base);
}
const browser = await chromium.launch({ executablePath: findChromium(), args: ["--no-sandbox"] });
const errors = [];
async function newPage() {
  const page = await (await browser.newContext({ viewport: { width: 1280, height: 900 } })).newPage();
  page.setDefaultTimeout(8_000);
  page.on("pageerror", (e) => errors.push(String(e)));
  return page;
}
// a screenshot at desktop and at phone width; neither may scroll sideways
async function shot(page, name) {
  for (const [w, h, tag] of [[1280, 900, "desktop"], [390, 844, "phone"]]) {
    await page.setViewportSize({ width: w, height: h });
    await pic(page, { path: path.join(SHOTS, `${name}-${tag}.png`), fullPage: true });
    if (!(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1))) throw new Error(`${name}: scrolls sideways at ${w}`);
  }
  await page.setViewportSize({ width: 1280, height: 900 });
}
const see = (page, sel) => page.locator(sel).first().waitFor();
const body = async (page) => (await page.locator("body").innerText()).replace(/\s+/g, " ");

const web = await newPage();
const local = await newPage();
const other = await newPage();
const open = (hash) => web.goto(SERVER + "/app/" + hash);
const openLocal = async (p, url, route) => {
  await p.goto("about:blank");
  await p.goto(await launch(url, route));
};

const api2 = async (p, method, body, who) => api(p, { method, body: body === undefined ? undefined : JSON.stringify(body) }, who);
const gone = async (page, text) => (await body(page)).includes(text) === false;

console.log("##### links and names on the local page");
await step("Devices and Approve link to the website of this server", async () => {
  await openLocal(local, A, "/devices");
  await local.getByRole("link", { name: "Open Computers on the website" }).waitFor();
  const d = await local.getByRole("link", { name: "Open Computers on the website" }).getAttribute("href");
  await shot(local, "local-devices");
  await openLocal(local, A, "/enroll");
  const e = await local.getByRole("link", { name: "Approve a computer on the website" }).getAttribute("href");
  await shot(local, "local-enroll");
  return d === SERVER + "/app/#/devices" && e === SERVER + "/app/#/enroll";
});
await step("computers with the same name show their fingerprint, also in the Remove dialog", async () => {
  await open("#/devices");
  await see(web, '[data-testid="device-fingerprint"]');
  const f = await web.getByTestId("device-fingerprint").allInnerTexts();
  await web.getByRole("button", { name: "Remove…" }).first().click();
  await see(web, '[data-testid="revoke-fingerprint"]');
  await shot(web, "web-revoke-twin");
  const t = await web.getByRole("dialog").innerText();
  await web.getByRole("dialog").getByRole("button", { name: "Cancel" }).click();
  return f.length === 2 && f[0] !== f[1] && f.some((x) => t.includes(x)) && t.includes("Connect this computer again") && !/enroll from scratch/.test(t);
});
await step("the approval pages give the true lifetime and name what can be seen", async () => {
  await open("#/enroll?code=ZZZZ-2222");
  await see(web, "text=No computer waiting for approval has that code");
  await shot(web, "web-enroll-nocode");
  const t = await body(web);
  return t.includes("10 minutes") && !t.includes("15 minutes") && t.includes("Get a new code");
});

console.log("##### paused is not in sync");
await step("this computer paused: a banner with Resume, no green line", async () => {
  foxsync(HOMEA, "pause");
  await openLocal(local, A, "/");
  await see(local, '[data-testid="paused-computer"]');
  await shot(local, "local-paused-computer");
  if (!(await gone(local, "Everything is in sync"))) return false;
  await local.getByRole("button", { name: "Resume on this computer" }).click();
  await local.getByTestId("paused-computer").waitFor({ state: "detached" });
  return !/paused/i.test(foxsync(HOMEA, "status"));
});
await step("the account paused: banner and Resume on the website", async () => {
  await api2("/app/api/settings", "PUT", { paused: true });
  await open("#/");
  await web.reload();
  await see(web, '[data-testid="paused-account"]');
  await shot(web, "web-paused-account");
  if (!(await gone(web, "Everything is in sync"))) return false;
  await web.getByRole("button", { name: "Resume for all computers" }).click();
  await web.getByTestId("paused-account").waitFor({ state: "detached" });
  return (await api("/app/api/settings")).paused === false;
});
await step("the account paused: the same in the local app", async () => {
  await api2("/app/api/settings", "PUT", { paused: true });
  await openLocal(local, A, "/");
  await see(local, '[data-testid="paused-account"]');
  await shot(local, "local-paused-account");
  if (!(await gone(local, "Everything is in sync"))) return false;
  await local.getByRole("button", { name: "Resume for all computers" }).click();
  await local.getByTestId("paused-account").waitFor({ state: "detached" });
  return (await api("/app/api/settings")).paused === false;
});

console.log("##### delete, undo, link again");
const account1 = (await api("/app/api/session")).account.id;
const profile = async (name, who) => (await api("/app/api/overview", {}, who)).profiles.find((p) => p.name === name);
const carol = "carol@example.org";
await step("before the computer notices a delete: no beginner's steps", async () => {
  await api2("/app/api/profiles/" + (await profile("Holiday", carol)).id, "PATCH", { deleted: true }, carol);
  await openLocal(other, C, "/");
  await other.getByText(/was deleted/).first().waitFor();
  await shot(other, "local-just-deleted");
  return gone(other, "Nothing to sync yet");
});
await step("a deleted and restored profile is not called in sync, and Sync again syncs it", async () => {
  const id = (await profile("Work")).id;
  await api2("/app/api/profiles/" + id, "PATCH", { deleted: true });
  try { foxsync(HOMEA, "sync"); } catch {}
  await api2("/app/api/profiles/" + id, "PATCH", { deleted: false });
  await openLocal(local, A, "/");
  await see(local, '[data-testid="notice-relink"]');
  await shot(local, "local-restored-notice");
  const t = await body(local);
  if (!t.includes('"Work" was deleted and restored') || t.includes("Everything is in sync") || !t.includes("Not synced on this computer")) return false;
  const reported = (await api("/app/api/overview")).devices.flatMap((d) => d.variants).filter((v) => v.profile_id === id);
  if (reported.length) throw new Error("the computer still reports the dropped link");
  await local.getByTestId("notice-relink").click();
  await local.getByRole("dialog").getByRole("button", { name: "Sync again" }).click();
  await local.getByTestId("deleted-notice").waitFor({ state: "detached" });
  return foxsync(HOMEA, "status").includes("Work");
});

console.log("##### sign-ups");
const dave = "dave@example.org";
const davePage = await (await browser.newContext({ viewport: { width: 1280, height: 900 }, extraHTTPHeaders: { "X-Dev-Email": dave } })).newPage();
davePage.setDefaultTimeout(8_000);
davePage.on("pageerror", (e) => errors.push(String(e)));
await step("the request page speaks of a computer that may still sync", async () => {
  await davePage.goto(SERVER + "/app/");
  await davePage.getByRole("button", { name: "Ask for an account" }).waitFor();
  await davePage.getByText("I was invited, or I had an account before").click();
  await shot(davePage, "web-signup");
  return (await body(davePage)).includes("a computer of yours still syncs");
});
await step("a denied request can be approved, and the person is in at once", async () => {
  await davePage.getByRole("button", { name: "Ask for an account" }).click();
  await davePage.getByText("Waiting for approval").first().waitFor();
  await api2(`/app/api/admin/signups/${dave}/deny`, "POST", {});
  await davePage.reload();
  await davePage.getByText("Your last request was refused").waitFor();
  await shot(davePage, "web-signup-denied");
  await open("#/admin/signups");
  await web.getByRole("combobox", { name: "Filter requests" }).selectOption("denied");
  await web.getByRole("button", { name: "Add to existing…" }).waitFor();
  await shot(web, "web-admin-denied");
  await web.getByRole("button", { name: "Approve as new account…" }).click();
  await web.getByRole("dialog").getByRole("button", { name: /Approve|Create/ }).click();
  await web.getByRole("button", { name: "Approve as new account…" }).waitFor({ state: "detached" });
  await davePage.getByRole("button", { name: "Check again" }).click();
  await davePage.getByRole("link", { name: "Computers", exact: true }).first().waitFor();
  return true;
});

console.log("##### a removed computer");
await step("the title does not claim someone removed it", async () => {
  const dev = (await api("/app/api/overview", {}, carol)).devices[0].id;
  await api2(`/app/api/devices/${dev}`, "DELETE", undefined, carol);
  await openLocal(other, C, "/");
  await see(other, '[data-testid="connect-again"]');
  await shot(other, "local-revoked");
  return (await body(other)).includes("or was off for more than half a year");
});
await step("no page errors", async () => errors.length === 0 || (console.log(errors), false));

await browser.close();
console.log(`== ${pass} passed, ${fail} failed`);
process.exit(fail ? 1 : 0);
