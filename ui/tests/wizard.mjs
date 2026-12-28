// First-run walkthrough end-to-end. Driven by agent/scripts/e2e-wizard.sh (scratch devices, own Worker).
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { spawn, spawnSync } from "node:child_process";
import { chromium } from "playwright";
import { launch } from "./launch.mjs";
import { pic } from "./icons.mjs";

const E = process.env;
const need = (k) => E[k] ?? (console.error("missing env " + k), process.exit(2));
const SERVER = need("WIZ_SERVER"), URL1 = need("WIZ_URL1"), URL2 = need("WIZ_URL2"), SHOTS = need("WIZ_SHOTS"), USER = need("WIZ_USER");
const HOME2 = need("WIZ_HOME2"), HOME3 = need("WIZ_HOME3"), URL3 = need("WIZ_URL3"), OTHER_KEY = need("WIZ_OTHER_KEY");

let shot = 0;
let pass = 0, fail = 0;
const ok = (m) => (pass++, console.log("  PASS: " + m));
const bad = (m, e) => (fail++, console.log("  FAIL: " + m + (e ? " -- " + String(e.message ?? e).split("\n").slice(0, 4).join(" | ") : "")));
async function step(name, fn) {
  try {
    if ((await fn()) === false) bad(name);
    else ok(name);
  } catch (e) {
    bad(name, e);
    for (const [i, p] of (globalThis.allPages ?? []).entries()) await p.screenshot({ path: path.join(SHOTS, `fail-${String(++shot).padStart(2, "0")}-page${i}.png`), fullPage: true }).catch(() => {});
  }
}
const api = async (p, init = {}) => (await fetch(SERVER + p, { ...init, headers: { "X-Dev-Email": USER, "Content-Type": "application/json", Origin: SERVER } })).json();
const approve = async (code) => (await fetch(SERVER + "/app/api/enrollments/approve", { method: "POST", headers: { "X-Dev-Email": USER, "Content-Type": "application/json", Origin: SERVER }, body: JSON.stringify({ user_code: code }) })).status;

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
const browser = await chromium.launch({ executablePath: findChromium(), args: ["--no-sandbox"] });
const ctxs = [];
async function newPage(extra = {}) {
  const ctx = await browser.newContext({ viewport: { width: 1100, height: 900 }, permissions: ["clipboard-read", "clipboard-write"], ...extra });
  ctxs.push(ctx);
  const page = await ctx.newPage();
  (globalThis.allPages ??= []).push(page);
  page.setDefaultTimeout(30_000);
  page.errors = [];
  page.on("pageerror", (e) => page.errors.push(String(e)));
  return page;
}
const snap = async (page, name) => {
  const f = path.join(SHOTS, `${String(++shot).padStart(2, "0")}-${name}.png`);
  await pic(page, { path: f, fullPage: true });
  console.log("    screenshot " + f);
};
const body = (page) => page.locator("body").innerText();

console.log("##### device 1: the first device of the account");
const p1 = await newPage();
await p1.goto(await launch(URL1));
await step("the walkthrough is shown on a fresh device, and the approve code with its link", async () => {
  await p1.getByRole("heading", { name: "Set up foxsync" }).waitFor();
  await p1.getByTestId("approve-code").waitFor();
  const code = (await p1.getByTestId("approve-code").innerText()).trim();
  const href = await p1.getByTestId("approve-link").getAttribute("href");
  await snap(p1, "d1-1-approve-code");
  p1.code = code;
  // a content blocker that switches the clipboard off: the older way still copies, and a real failure is said
  await p1.evaluate(() => { navigator.clipboard.real = navigator.clipboard.writeText; navigator.clipboard.writeText = () => Promise.reject(new Error("blocked")); });
  await p1.getByRole("button", { name: "Copy code" }).click();
  await p1.getByText("Copied", { exact: true }).waitFor();
  if ((await p1.evaluate(() => navigator.clipboard.readText())) !== code) throw new Error("the code is not on the clipboard");
  await p1.evaluate(() => { document.execCommand = () => false; });
  await p1.getByRole("button", { name: "Copy code" }).click();
  await p1.getByText("Copy failed, select it by hand").waitFor();
  await p1.evaluate(() => { delete document.execCommand; delete navigator.clipboard.writeText; });
  return /^[A-Z0-9]{4}-[A-Z0-9]{4}$/.test(code) && href === `${SERVER}/app/#/enroll?code=${code}`;
});
await step("clicking the link opens the web approval page with the code filled in; Approve completes the enrollment", async () => {
  const web = await newPage({ extraHTTPHeaders: { "X-Dev-Email": USER } });
  const [pop] = await Promise.all([p1.context().waitForEvent("page"), p1.getByTestId("approve-link").click()]);
  await pop.setViewportSize({ width: 1000, height: 700 });
  // the popup is in the wizard's context (no dev identity header): open the same URL in the signed-in context
  const href = pop.url();
  await pop.close();
  await web.goto(href);
  await web.getByRole("button", { name: /^Yes, connect it( to my account)?$/ }).waitFor();
  await snap(web, "d1-2-web-approval-page");
  await web.getByRole("button", { name: /^Yes, connect it( to my account)?$/ }).click();
  await web.getByText(/is connected\./).waitFor();
  return true;
});
let recovery = "";
await step("first device: the recovery key is shown, Continue needs the confirmation", async () => {
  await p1.getByTestId("recovery-key").waitFor();
  recovery = (await p1.getByTestId("recovery-key").innerText()).trim();
  await snap(p1, "d1-3-recovery-key");
  const btn = p1.getByRole("button", { name: "Continue", exact: true });
  if (!(await btn.isDisabled())) throw new Error("Continue was enabled before the confirmation");
  return /^fsrk1[a-z0-9-]{20,}$/.test(recovery) || (console.log("    key looks like: " + recovery.slice(0, 12) + "..." + recovery.length), false);
});
await step("copy puts the key on the clipboard", async () => {
  await p1.getByRole("button", { name: "Copy", exact: true }).click();
  return (await p1.evaluate(() => navigator.clipboard.readText())) === recovery;
});
await step("reloading the page keeps showing the same recovery key (not lost before it is confirmed)", async () => {
  await p1.reload();
  await p1.getByTestId("recovery-key").waitFor();
  return (await p1.getByTestId("recovery-key").innerText()).trim() === recovery;
});
await step("confirm and continue to the profile list", async () => {
  await p1.getByLabel("I have saved my recovery key somewhere safe").check();
  await p1.getByRole("button", { name: "Continue", exact: true }).click();
  await p1.getByRole("heading", { name: "Choose what to sync" }).waitFor();
  return true;
});
await step("profiles step lists the Firefox profile and the Profile Group by its group name", async () => {
  await p1.getByLabel("Sync Work group").waitFor();
  await p1.getByLabel("Sync default-release").waitFor();
  await snap(p1, "d1-4-choose-profiles");
  return true;
});
await step("rename, tick both, Start syncing uploads them and shows Done", async () => {
  const row = p1.locator("li", { has: p1.getByLabel("Sync default-release") });
  await row.getByLabel("Name in foxsync").fill("Wiz main");
  const row2 = p1.locator("li", { has: p1.getByLabel("Sync Work group") });
  if (!(await row2.getByLabel("Sync Work group").isChecked())) throw new Error("profiles should default to ticked on the first device");
  await p1.getByRole("button", { name: "Start syncing" }).click();
  await p1.getByRole("heading", { name: "You're all set" }).waitFor({ timeout: 90_000 });
  await snap(p1, "d1-5-done");
  return /tray/i.test(await body(p1)) && /application menu/i.test(await body(p1));
});
await step("the server has both profiles with a pushed head", async () => {
  const ov = await api("/app/api/overview");
  const names = ov.profiles.map((p) => p.name).sort();
  const pushed = ov.profiles.every((p) => p.layers && Object.values(p.layers).some((l) => l && l.head));
  console.log("    server profiles: " + names.join(", ") + " layers=" + JSON.stringify(ov.profiles.map((p) => Object.fromEntries(Object.entries(p.layers ?? {}).map(([k, v]) => [k, !!v?.head])))));
  return names.join(",") === "Wiz main,Work group" && pushed;
});
await step("Open foxsync leaves the walkthrough for the overview", async () => {
  await p1.getByRole("button", { name: "Open foxsync" }).click();
  await p1.getByText("Wiz main").first().waitFor();
  await snap(p1, "d1-6-overview");
  return true;
});
await step("a reload shows the overview, not the walkthrough again", async () => {
  await p1.reload();
  await p1.getByText("Wiz main").first().waitFor();
  return !(await body(p1)).includes("Set up foxsync");
});


console.log("##### device 1: show the recovery key again from the Account page (local mode only)");
await step("Account page: Show recovery key asks for a confirmation first, then shows the same key", async () => {
  await p1.getByRole("link", { name: "Account" }).click();
  await p1.getByRole("heading", { name: "Account", level: 1 }).waitFor();
  const show = p1.getByRole("button", { name: "Show recovery key", exact: true });
  await show.waitFor();
  if ((await p1.getByTestId("shown-recovery-key").count()) !== 0) throw new Error("a key was visible before the confirmation");
  await snap(p1, "rk-1-account-show-button");
  await show.click();
  await p1.getByText(/Anyone with this key and access to your account data can read your profiles/).waitFor();
  if ((await p1.getByTestId("shown-recovery-key").count()) !== 0) throw new Error("a key was visible on the confirmation step");
  await snap(p1, "rk-2-account-confirm");
  await p1.getByRole("button", { name: /I understand, show the key/ }).click();
  await p1.getByTestId("shown-recovery-key").first().waitFor();
  await snap(p1, "rk-3-account-key-shown");
  return (await p1.getByTestId("shown-recovery-key").first().innerText()).trim() === recovery;
});
await step("Account page: Copy puts the key on the clipboard; Hide removes it from the page", async () => {
  await p1.getByRole("button", { name: "Copy", exact: true }).click();
  if ((await p1.evaluate(() => navigator.clipboard.readText())) !== recovery) return false;
  const [dl] = await Promise.all([p1.waitForEvent("download"), p1.getByRole("button", { name: "Save as a file" }).click()]);
  const txt = fs.readFileSync(await dl.path(), "utf8");
  if (!txt.includes(recovery)) throw new Error("the saved file does not contain the key");
  await p1.getByRole("button", { name: "Hide", exact: true }).click();
  await p1.getByRole("button", { name: "Show recovery key", exact: true }).waitFor();
  return (await p1.getByTestId("shown-recovery-key").count()) === 0 && !(await body(p1)).includes(recovery);
});
await step("the recovery-key endpoint refuses GET and a cross-site Origin", async () => {
  const u = new URL(URL1);
  const token = new URLSearchParams(u.hash.replace(/^#/, "")).get("t") ?? "";
  const h = { Authorization: "Bearer " + token, "Content-Type": "application/json" };
  const base = u.origin + "/local-api/recovery-key";
  const g = await fetch(base, { headers: h });
  const x = await fetch(base, { method: "POST", headers: { ...h, Origin: "http://evil.example" }, body: "{}" });
  const okr = await fetch(base, { method: "POST", headers: h, body: "{}" });
  console.log("    GET " + g.status + ", cross-site POST " + x.status + ", POST " + okr.status);
  return g.status !== 200 && x.status === 403 && okr.status === 200;
});

console.log("##### device 2: a second computer of the same account");
const p2 = await newPage();
await p2.goto(await launch(URL2));
await step("device 2 gets its own code; approve it via the API as the account owner", async () => {
  await p2.getByTestId("approve-code").waitFor();
  const code = (await p2.getByTestId("approve-code").innerText()).trim();
  await snap(p2, "d2-1-approve-code");
  return (await approve(code)) === 200;
});
let fp = "";
await step("device 2 offers both ways to unlock side by side: recovery key and another computer, with its fingerprint", async () => {
  await p2.getByRole("heading", { name: "Unlock your encrypted profiles on this computer" }).waitFor();
  await p2.getByRole("heading", { name: "Unlock with recovery key" }).waitFor();
  await p2.getByRole("heading", { name: "Get it from another computer" }).waitFor();
  await p2.getByTestId("recovery-input").waitFor();
  fp = (await p2.getByTestId("fingerprint").innerText()).trim();
  await snap(p2, "d2-2-waiting-for-key");
  await snap(p2, "rk-4-key-step-two-choices");
  return /^[A-Z2-7]{4}(-[A-Z2-7]{4}){3}$/.test(fp);
});
await step("device 1's GUI shows a banner that a device waits for a key, with a Share key button", async () => {
  await p1.goto(await launch(URL1)); // only the hash differs: the page reloads by itself
  await p1.getByTestId("key-request").waitFor({ timeout: 25_000 });
  await snap(p1, "d1-7-key-request-banner");
  return true;
});
let shareCode = "";
await step("share the key from device 1: wrong fingerprint is refused, the right one works", async () => {
  await p1.getByTestId("key-request").getByRole("link", { name: /Share key/ }).click();
  await p1.getByRole("button", { name: /Share key…/ }).first().click();
  const dlg = p1.getByRole("dialog");
  const input = dlg.getByLabel(/Code shown on/);
  await input.fill("AAAA-AAAA-AAAA-AAAA");
  if (!(await dlg.getByRole("button", { name: "Share key", exact: true }).isDisabled())) throw new Error("a wrong fingerprint enabled the button");
  await input.fill(fp);
  await snap(p1, "d1-8-share-key-dialog");
  await dlg.getByRole("button", { name: "Share key", exact: true }).click();
  await p1.getByText(/The key was sent to/).first().waitFor();
  shareCode = (await p1.getByTestId("share-codes").locator("code").first().innerText()).trim();
  return /^[A-Z2-7]{4}-[A-Z2-7]{4}$/.test(shareCode);
});
await step("device 2 does NOT trust the key until the check code is typed: wrong code refused, right code accepted", async () => {
  await p2.getByTestId("offer-input").waitFor({ timeout: 60_000 });
  if ((await p2.locator("body").innerText()).includes(shareCode)) throw new Error("the new computer shows the code that has to be typed on it");
  await snap(p2, "d2-2b-confirm-key-code");
  await p2.getByTestId("offer-input").fill("AAAA-AAAA");
  await p2.getByTestId("offer-confirm").click();
  await p2.getByText(/not the code on your other computer/).first().waitFor();
  await p2.getByTestId("offer-input").fill(shareCode);
  await p2.getByTestId("offer-confirm").click();
  return true;
});
await step("device 2 moves to the profile list once the key is confirmed", async () => {
  await p2.getByRole("heading", { name: "Choose what to sync" }).waitFor({ timeout: 60_000 });
  await snap(p2, "d2-3-choose-profiles");
  return true;
});
await step("device 2 joins the synced profile (its files are replaced, backup first) and shows Done", async () => {
  const wiz = p2.getByRole("group", { name: "Wiz main" });
  if (!(await wiz.getByLabel(/Add it as a separate Firefox profile/).isChecked())) throw new Error("a profile of its own is not chosen beforehand");
  await wiz.getByLabel(/Put it into the Firefox I use here/).check();
  await p2.getByRole("group", { name: "Work group" }).getByLabel("Not on this computer").check();
  await snap(p2, "d2-4-join-existing");
  await p2.getByRole("button", { name: "Start syncing" }).click();
  await p2.getByRole("heading", { name: "You're all set" }).waitFor({ timeout: 90_000 });
  await snap(p2, "d2-5-done");
  return true;
});
await step("device 2's profile now holds device 1's marker pref", async () => {
  const prefs = fs.readFileSync(path.join(HOME2, ".mozilla/firefox/xyz789.default/prefs.js"), "utf8");
  return prefs.includes("wizard.marker") && prefs.includes("from-device-1");
});
await step("device 2 finishes and sees the overview with the shared profile", async () => {
  await p2.getByRole("button", { name: "Open foxsync" }).click();
  await p2.getByText("Wiz main").first().waitFor();
  await snap(p2, "d2-6-overview");
  return true;
});


console.log("##### device 3: a third computer unlocks with the recovery key (no sharing from another device)");
const p3 = await newPage();
await p3.goto(await launch(URL3));
await step("device 3 gets its own code; approve it", async () => {
  await p3.getByTestId("approve-code").waitFor();
  const code = (await p3.getByTestId("approve-code").innerText()).trim();
  return (await approve(code)) === 200;
});
await step("device 3 shows the two equal choices", async () => {
  await p3.getByRole("heading", { name: "Unlock with recovery key" }).waitFor();
  await p3.getByRole("heading", { name: "Get it from another computer" }).waitFor();
  return (await p3.getByRole("button", { name: "Unlock", exact: true }).isDisabled()) && /^[A-Z2-7]{4}(-[A-Z2-7]{4}){3}$/.test((await p3.getByTestId("fingerprint").innerText()).trim());
});
const unlockBtn = p3.getByRole("button", { name: "Unlock", exact: true });
await step("a mistyped key is refused as a typing mistake (checksum)", async () => {
  const chars = recovery.split("");
  const i = chars.length - 4; // flip a character inside the checksum
  chars[i] = chars[i] === "q" ? "p" : "q";
  await p3.getByTestId("recovery-input").fill(chars.join(""));
  await unlockBtn.click();
  await p3.getByText(/typing mistake/).waitFor();
  await snap(p3, "rk-5-wrong-key-typo");
  return true;
});
await step("something that is not a recovery key is refused with its own message", async () => {
  await p3.getByTestId("recovery-input").fill("hello world this is not a key");
  await unlockBtn.click();
  await p3.getByText(/not a foxsync recovery key/).waitFor();
  return true;
});
await step("a valid recovery key of ANOTHER account is refused as belonging to a different account", async () => {
  await p3.getByTestId("recovery-input").fill(OTHER_KEY);
  await unlockBtn.click();
  await p3.getByText(/belongs to a different account/).waitFor();
  await snap(p3, "rk-6-wrong-key-other-account");
  return true;
});
await step("the right key, typed without dashes, in capitals, with spaces around it, unlocks this computer", async () => {
  await p3.getByTestId("recovery-input").fill("  " + recovery.replaceAll("-", "").toUpperCase() + " ");
  await snap(p3, "rk-7-recovery-key-entered");
  await unlockBtn.click();
  await p3.getByRole("heading", { name: "Choose what to sync" }).waitFor({ timeout: 60_000 });
  await snap(p3, "d3-3-choose-profiles");
  return true;
});
await step("device 3 joins the synced profile and ends up with device 1's marker pref", async () => {
  const wiz = p3.getByRole("group", { name: "Wiz main" });
  if (!(await wiz.getByLabel(/Add it as a separate Firefox profile/).isChecked())) throw new Error("a profile of its own is not chosen beforehand");
  await wiz.getByLabel(/Put it into the Firefox I use here/).check();
  await p3.getByRole("group", { name: "Work group" }).getByLabel("Not on this computer").check();
  await p3.getByRole("button", { name: "Start syncing" }).click();
  await p3.getByRole("heading", { name: "You're all set" }).waitFor({ timeout: 90_000 });
  await snap(p3, "rk-8-device3-done");
  const prefs = fs.readFileSync(path.join(HOME3, ".mozilla/firefox/xyz789.default/prefs.js"), "utf8");
  console.log("    device 3 prefs.js: " + prefs.length + " bytes, marker " + prefs.includes("wizard.marker"));
  return prefs.includes("wizard.marker") && prefs.includes("from-device-1");
});

console.log("##### device 5: a new computer with only new, empty profiles brings the synced profiles here (0.10.4)");
const HOME5 = need("WIZ_HOME5"), URL5 = need("WIZ_URL5");
const p5 = await newPage();
await p5.goto(await launch(URL5));
await step("device 5: approve, unlock with the recovery key, reach the profile step", async () => {
  await p5.getByTestId("approve-code").waitFor();
  const code = (await p5.getByTestId("approve-code").innerText()).trim();
  if ((await approve(code)) !== 200) return false;
  await p5.getByTestId("recovery-input").fill(recovery);
  await p5.getByRole("button", { name: "Unlock", exact: true }).click();
  await p5.getByRole("heading", { name: "Choose what to sync" }).waitFor({ timeout: 60_000 });
  return true;
});
await step("each synced profile is offered with a profile of its own chosen beforehand", async () => {
  await p5.getByTestId("setup-remote").waitFor();
  await snap(p5, "d5-1-synced-profiles");
  for (const [name, family] of [["Wiz main", "Firefox"], ["Work group", "Waterfox"]])
    if (!(await p5.getByRole("group", { name }).getByLabel(`Add it as a separate ${family} profile`).isChecked())) throw new Error(name + " is not chosen beforehand");
  return true;
});
await step("Start syncing creates Wiz main as a profile of its own, filled from the server", async () => {
  await p5.getByRole("group", { name: "Work group" }).getByLabel("Not on this computer").check();
  await p5.getByRole("button", { name: "Start syncing" }).click();
  // 0.11.0: the adds run in the background: the walkthrough moves on at once and the queue shows the progress
  await p5.getByRole("heading", { name: "You're all set" }).waitFor({ timeout: 120_000 });
  await p5.getByTestId("queue").waitFor();
  if (!(await p5.getByRole("button", { name: "Open foxsync" }).isEnabled())) throw new Error("the walkthrough is blocked while profiles are added");
  await snap(p5, "d5-2-done");
  await p5.locator('[data-testid="queue-item"]').first().waitFor();
  await p5.locator('[data-testid="queue-item"]:not([data-state="done"])').first().waitFor({ state: "detached", timeout: 90_000 });
  const cfg = JSON.parse(fs.readFileSync(path.join(HOME5, ".config/foxsync/config.json"), "utf8"));
  const ms = cfg.mappings.filter((m) => m.logical_name === "Wiz main");
  const ff = ms.find((m) => m.family === "firefox");
  if (!ff) throw new Error("mappings: " + JSON.stringify(cfg.mappings.map((m) => [m.family, m.logical_name])));
  if (!fs.readFileSync(path.join(ff.path, "prefs.js"), "utf8").includes("from-device-1")) throw new Error("firefox copy lacks the marker pref");
  if (cfg.mappings.some((m) => m.logical_name === "Work group")) throw new Error("Work group was linked although unticked");
  return true;
});
await step("a synced profile with nothing linked here: Add to Waterfox on its page works", async () => {
  await p5.getByRole("button", { name: "Open foxsync" }).click();
  await p5.locator("article", { hasText: "Work group" }).locator("h3 a").click();
  await p5.getByRole("heading", { level: 1, name: "Work group" }).waitFor();
  await p5.getByTestId("add-waterfox").click();
  const dlg = p5.locator("dialog[open]");
  await dlg.getByText("Shared by both browsers").waitFor();
  await dlg.getByRole("button", { name: "Add to Waterfox" }).click();
  await p5.locator('[data-testid="queue-item"][data-state="done"]', { hasText: "Work group" }).waitFor({ timeout: 60_000 });
  await snap(p5, "d5-3-add-to-waterfox");
  const cfg = JSON.parse(fs.readFileSync(path.join(HOME5, ".config/foxsync/config.json"), "utf8"));
  const wg = cfg.mappings.find((m) => m.logical_name === "Work group" && m.family === "waterfox");
  if (!wg) throw new Error("Work group not linked in Waterfox");
  return fs.readFileSync(path.join(wg.path, "prefs.js"), "utf8").includes("waterfox.ui.theme");
});

console.log("##### device 5 is revoked: the page offers the way back, and its profiles stay linked");
const cfg5 = () => JSON.parse(fs.readFileSync(path.join(HOME5, ".config/foxsync/config.json"), "utf8"));
const run5 = (...a) => spawnSync(need("WIZ_FS"), a, { env: { ...process.env, FOXSYNC_HOME: HOME5 }, encoding: "utf8", timeout: 60_000 });
const revoke5 = async () => {
  const r = await fetch(`${SERVER}/app/api/devices/${cfg5().device_id}`, { method: "DELETE", headers: { "X-Dev-Email": USER, "Content-Type": "application/json", Origin: SERVER } });
  if (!r.ok) throw new Error("revoke: HTTP " + r.status);
};
await step("a one-time link pasted into a tab that already shows foxsync signs that tab in", async () => {
  const tab = await newPage();
  await tab.goto(new URL(URL5).origin + "/"); // no code: this tab cannot talk to foxsync
  await tab.getByText("Cannot talk to foxsync").waitFor();
  await tab.evaluate((u) => { location.href = u; }, await launch(URL5)); // same page, other fragment: what a paste does
  await tab.getByRole("link", { name: "Profiles", exact: true }).first().waitFor({ timeout: 10_000 });
  return true;
});
const before5 = cfg5();
const dlog = fs.openSync(path.join(HOME5, "daemon5.log"), "w");
const daemon5 = spawn(need("WIZ_FS"), ["daemon", "--tick", "1s", "--poll-every", "1s"], { env: { ...process.env, FOXSYNC_HOME: HOME5, FOXSYNC_TEST_RETRY_MS: "500", FOXSYNC_TEST_KEYS_MS: "1000" }, stdio: ["ignore", dlog, dlog] });
const daemonSays = async (t) => {
  for (let i = 0; i < 60; i++) {
    if (fs.readFileSync(path.join(HOME5, "daemon5.log"), "utf8").includes(t)) return true;
    await new Promise((r) => setTimeout(r, 500));
  }
  throw new Error("daemon log lacks: " + t);
};
await step("revoked: the overview says so and has the button; the new code works like the first one", async () => {
  await daemonSays("engine ready");
  await revoke5();
  const note = path.join(HOME5, ".local/share/foxsync/rejected.json"); // what the tray reads
  for (let i = 0; i < 60 && !fs.existsSync(note); i++) await new Promise((r) => setTimeout(r, 500));
  if (!fs.existsSync(note)) throw new Error("the background sync did not note that this computer was removed");
  await p5.reload();
  await p5.getByText("This computer was removed, or was off for more than half a year").waitFor();
  await snap(p5, "d5-4-revoked");
  await p5.getByTestId("connect-again").click();
  await p5.getByTestId("approve-code").waitFor();
  await snap(p5, "d5-5-connect-again-code");
  if (cfg5().device_id !== before5.device_id) throw new Error("the configuration changed before the approval");
  if ((await approve((await p5.getByTestId("approve-code").innerText()).trim())) !== 200) throw new Error("approve failed");
  await p5.getByRole("heading", { name: "You're all set" }).waitFor();
  await p5.getByRole("button", { name: "Open foxsync" }).click();
  await p5.getByRole("link", { name: "Profiles", exact: true }).first().click();
  await p5.locator("article", { hasText: "Wiz main" }).waitFor({ timeout: 10_000 });
  await p5.getByText("This computer was removed, or was off for more than half a year").waitFor({ state: "detached" });
  return true;
});
await step("connected again: a new device with the same profiles and keys, which syncs; the background sync goes on by itself", async () => {
  const now = cfg5();
  if (now.device_id === before5.device_id) throw new Error("same device id");
  if (now.device_name !== before5.device_name) throw new Error("the name changed: " + now.device_name);
  if (JSON.stringify(now.mappings.map((m) => [m.path, m.logical_id])) !== JSON.stringify(before5.mappings.map((m) => [m.path, m.logical_id]))) throw new Error("the linked profiles changed");
  await daemonSays("this computer was connected again");
  const r = run5("sync");
  if (r.status !== 0) throw new Error("sync: " + r.stdout + r.stderr);
  return true;
});
await step("a computer that is accepted cannot be connected again by mistake", async () => {
  const id = cfg5().device_id;
  const r = run5("enroll");
  return r.status !== 0 && /already connected/.test(r.stderr + r.stdout) && cfg5().device_id === id;
});
await step("revoked again: `foxsync enroll` without any option connects it again", async () => {
  const id = cfg5().device_id;
  await revoke5();
  const p = spawn(need("WIZ_FS"), ["enroll"], { env: { ...process.env, FOXSYNC_HOME: HOME5 }, stdio: ["ignore", "pipe", "pipe"] });
  let out = "";
  p.stdout.on("data", (d) => (out += d));
  p.stderr.on("data", (d) => (out += d));
  const done = new Promise((r) => p.on("exit", r));
  for (let i = 0; i < 40 && !/enter the code:\s+\S+/.test(out); i++) await new Promise((r) => setTimeout(r, 250));
  const m = /enter the code:\s+(\S+)/.exec(out);
  if (!m) throw new Error("no code: " + out);
  if ((await approve(m[1])) !== 200) throw new Error("approve failed");
  if ((await done) !== 0) throw new Error(out);
  const s = run5("sync");
  if (s.status !== 0) throw new Error("sync: " + s.stdout + s.stderr);
  return cfg5().device_id !== id && cfg5().mappings.length === before5.mappings.length;
});

// uninstall (design 89), with the program in the computer's own folder, as the installer puts it
const EXE5 = path.join(HOME5, ".local/bin/foxsync");
const own5 = (...args) => spawnSync(EXE5, args, { env: { ...process.env, FOXSYNC_HOME: HOME5 }, encoding: "utf8" });
const install5 = () => {
  fs.mkdirSync(path.dirname(EXE5), { recursive: true });
  fs.copyFileSync(need("WIZ_FS"), EXE5);
  fs.chmodSync(EXE5, 0o755);
};
const prefs5 = () => [".mozilla", ".waterfox"].flatMap((d) => fs.readdirSync(path.join(HOME5, d), { recursive: true }).map((f) => [d, f, fs.statSync(path.join(HOME5, d, f)).size].join(" "))).sort().join("\n"); // every browser file
await step("foxsync uninstall: the program, the background sync and the page go; settings and profiles stay, and a new install goes on", async () => {
  install5();
  const [had, prefs] = [cfg5(), prefs5()];
  const r = own5("uninstall", "--yes");
  if (r.status !== 0) throw new Error(r.stdout + r.stderr);
  for (let i = 0; i < 40 && daemon5.exitCode === null; i++) await new Promise((r) => setTimeout(r, 100));
  if (daemon5.exitCode !== 0) throw new Error("the background sync still runs: " + r.stdout);
  if (fs.existsSync(EXE5)) throw new Error("the program is still there: " + r.stdout);
  if (await fetch(new URL(p5.url()).origin + "/ui-config.json").catch(() => null)) throw new Error("the page server still runs");
  const bar = p5.locator("#server-gone"); // the open page says so, on top and readable
  await bar.waitFor({ timeout: 60_000 });
  if ((await bar.evaluate((e) => getComputedStyle(e).position)) !== "fixed") throw new Error("the bar has no style");
  if (JSON.stringify(cfg5()) !== JSON.stringify(had) || prefs5() !== prefs) throw new Error("settings or profile changed");
  install5();
  const s = own5("sync");
  if (s.status !== 0) throw new Error("sync after the new install: " + s.stdout + s.stderr);
  return true;
});
await step("uninstall in the app: hold the button; the account no longer has this computer and only the profiles are left", async () => {
  const g = own5("gui", "--no-open");
  const prefs = prefs5();
  const id = cfg5().device_id;
  await p5.goto(g.stdout.split("\n")[0].trim());
  await p5.reload();
  await p5.getByRole("link", { name: "Settings", exact: true }).click();
  await p5.getByTestId("uninstall").scrollIntoViewIfNeeded();
  await p5.getByLabel(/Also remove this computer/).check();
  await snap(p5, "d5-6-uninstall");
  const b = p5.getByRole("button", { name: "Uninstall foxsync" });
  await b.click(); // a plain click does nothing
  if (!fs.existsSync(EXE5)) throw new Error("removed by a click");
  await b.hover();
  await p5.mouse.down();
  await p5.waitForTimeout(3300);
  await p5.mouse.up();
  await p5.getByTestId("uninstalled").waitFor({ timeout: 40_000 });
  await snap(p5, "d5-7-uninstalled");
  if (await p5.getByText("Please look at this").count()) throw new Error("notes: " + (await p5.getByTestId("uninstalled").innerText()));
  const left = () => [EXE5, path.join(HOME5, ".local/share/foxsync"), path.join(HOME5, ".config/foxsync")].filter((f) => fs.existsSync(f));
  for (let i = 0; i < 40 && (left().length || (await fetch(new URL(p5.url()).origin + "/ui-config.json").catch(() => null))); i++) await new Promise((r) => setTimeout(r, 250));
  if (left().length) throw new Error("still there: " + left());
  await p5.waitForTimeout(1000);
  if (left().length) throw new Error("written again: " + left());
  if (prefs5() !== prefs) throw new Error("the profile changed");
  if (await p5.getByText("Open it again from").count()) throw new Error("the page complains that its server is gone");
  const ov = await api("/app/api/overview");
  const d = ov.devices.find((x) => x.id === id);
  if (d && !d.revoked_at) throw new Error("the account still has this computer");
  return true;
});
if (daemon5.exitCode === null) daemon5.kill("SIGTERM");

for (const [n, p] of [["device 1", p1], ["device 2", p2], ["device 3", p3], ["device 5", p5]]) if (p.errors.length) bad(n + " page errors", new Error(p.errors.join(" | ")));
for (const c of ctxs) await c.close();
await browser.close();
console.log(`== ${pass} passed, ${fail} failed`);
process.exit(fail ? 1 : 0);
