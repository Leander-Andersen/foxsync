// 0.5.0 GUI flows end-to-end: visible confirmation (timestamps, refresh stamps, sync results), "Sync all now",
// profile management (create / add to a browser / copy / unlink / delete), the sync schedule, and the web app's
// "Ask my computers to sync". Driven by agent/scripts/e2e-guimanage.sh (scratch devices, local Worker).
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { chromium } from "playwright";
import { launch } from "./launch.mjs";

const E = process.env;
const need = (k) => E[k] ?? (console.error("missing env " + k), process.exit(2));
const SERVER = need("GM_SERVER"), URL_A = need("GM_URL_A"), SHOTS = need("GM_SHOTS"), USER = need("GM_USER"), HOME_A = need("GM_HOME_A"), FS = need("GM_FS");
const PA = need("GM_PA");

let shot = 0, pass = 0, fail = 0;
const ok = (m) => (pass++, console.log("  PASS: " + m));
const bad = (m, e) => (fail++, console.log("  FAIL: " + m + (e ? " -- " + String(e.message ?? e).split("\n").slice(0, 4).join(" | ") : "")));
const pages = [];
async function step(name, fn) {
  try {
    if ((await fn()) === false) bad(name);
    else ok(name);
  } catch (e) {
    bad(name, e);
    for (const [i, p] of pages.entries()) await p.screenshot({ path: path.join(SHOTS, `fail-${String(++shot).padStart(2, "0")}-page${i}.png`), fullPage: true }).catch(() => {});
  }
}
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
async function newPage(extra = {}) {
  const ctx = await browser.newContext({ viewport: { width: 1100, height: 1000 }, ...extra });
  const page = await ctx.newPage();
  pages.push(page);
  page.setDefaultTimeout(30_000);
  return page;
}
const snap = async (page, name) => {
  const f = path.join(SHOTS, `${String(++shot).padStart(2, "0")}-${name}.png`);
  await page.screenshot({ path: f, fullPage: true });
  console.log("    screenshot " + f);
};
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const cli = async (...args) => {
  const { execFileSync } = await import("node:child_process");
  try {
    return execFileSync(FS, args, { env: { ...process.env, FOXSYNC_HOME: HOME_A }, encoding: "utf8", stdio: ["ignore", "pipe", "pipe"] });
  } catch (e) {
    return "EXIT " + e.status + "\n" + (e.stdout ?? "") + (e.stderr ?? "");
  }
};

console.log("##### local GUI, device A");
const a = await newPage();
await a.goto(await launch(URL_A));
await a.getByRole("heading", { name: "Profiles" }).waitFor();

await step("overview: the Refresh button shows an 'Updated hh:mm:ss' stamp and it moves after a refresh", async () => {
  const stamp = a.getByTestId("updated-stamp").first();
  await a.waitForFunction(() => /Updated \d\d:\d\d:\d\d/.test(document.querySelector('[data-testid="updated-stamp"]')?.textContent ?? ""));
  const t1 = await stamp.innerText();
  await sleep(1200);
  await a.getByTestId("refresh").first().click();
  await a.waitForFunction((t) => (document.querySelector('[data-testid="updated-stamp"]')?.textContent ?? "") !== t, t1);
  return true;
});
await step("overview: the card says 'Last synced hh:mm by <device>' and 'Checked'; the header says when this computer last checked", async () => {
  await a.getByTestId("toggle-all").or(a.locator("button.ptoggle")).first().click(); // the cards start closed
  const line = await a.getByTestId("head-line").first().innerText();
  const chk = await a.getByTestId("checked-card").first().innerText();
  const top = await a.getByTestId("checked-line").innerText();
  await snap(a, "a1-overview");
  return /Last synced \d\d:\d\d by machine-[AB]/.test(line) && /Checked/.test(chk) && /last checked with the server at/.test(top);
});
await step("Sync all now: a result stays on the page with a time, both directions per profile", async () => {
  await a.getByTestId("sync-all").click();
  await a.getByTestId("sync-report").waitFor();
  const t = await a.getByTestId("sync-report").innerText();
  await snap(a, "a2-sync-all-result");
  return /Sync all at \d\d:\d\d:\d\d/.test(t) && /Uploaded:\s*nothing changed/.test(t) && /Downloaded:\s*nothing new/.test(t) && /Main profile/.test(t);
});
await step("the result is still there after a refresh (not only a toast)", async () => {
  await a.getByTestId("refresh").first().click();
  await sleep(500);
  return (await a.getByTestId("sync-report").count()) === 1;
});

console.log("##### profile page: Sync now, layers with the committing device");
await a.getByRole("link", { name: "Main profile" }).first().click();
await a.getByRole("heading", { level: 1, name: "Main profile" }).waitFor();
await step("profile page has its own refresh bar and each layer shows its last change with the device", async () => {
  await a.getByTestId("updated-stamp").first().waitFor();
  const t = await a.getByTestId("layer-time-common").innerText();
  return /\(\d\d:\d\d by machine-[AB]\)/.test(t);
});
fs.appendFileSync(path.join(PA, "user.js"), '\nuser_pref("gm.marker", "edited-in-gui-test");\n');
await step("Sync now after a local edit: result says what was uploaded, with a time", async () => {
  await a.getByTestId("sync-now").click();
  await a.getByTestId("sync-report").waitFor();
  await a.waitForFunction(() => /Uploaded:\s*common/.test(document.querySelector('[data-testid="sync-report"]')?.textContent ?? ""));
  const t = await a.getByTestId("sync-report").innerText();
  await snap(a, "a3-profile-sync-result");
  return /Last sync at \d\d:\d\d:\d\d/.test(t) && /Downloaded:\s*nothing new/.test(t);
});

console.log("##### Add to Waterfox / Copy / Unlink / Link");
await step("Add to Waterfox explains what is shared and what is browser-specific, then creates the linked profile", async () => {
  await a.getByTestId("add-waterfox").click();
  const dlg = a.locator("dialog[open]");
  await dlg.getByText("Shared by both browsers").waitFor();
  await dlg.getByText("Stays with each browser").waitFor();
  await snap(a, "a4-add-to-waterfox");
  await a.getByTestId("add-confirm").click();
  // queued: the dialog is gone at once and the queue shows the item; the button turns into a disabled note
  await a.locator("dialog[open]").waitFor({ state: "detached", timeout: 3000 });
  await a.getByTestId("queue-item").first().waitFor();
  const btn = a.getByTestId("add-waterfox");
  const t = await btn.innerText();
  if (!/Adding to Waterfox|Queued for Waterfox/.test(t) || !(await btn.isDisabled())) throw new Error("add button not disabled/relabelled: " + t);
  await snap(a, "a4b-queue-working");
  await a.locator('[data-testid="queue-item"][data-state="done"]').first().waitFor({ timeout: 60000 });
  await a.getByText(/now exists in Waterfox too/).first().waitFor();
  await snap(a, "a4c-queue-done");
  await a.getByTestId("queue-clear").click();
  await a.getByTestId("queue").waitFor({ state: "detached" });
  await a.getByRole("button", { name: "Open in Waterfox" }).waitFor();
  const j = JSON.parse(await cli("profiles", "--json"));
  return j.some((p) => p.family === "waterfox" && p.logical_name === "Main profile");
});
await step("Copy into a new profile: one-time, unlinked", async () => {
  await a.getByTestId("copy-profile").click();
  await a.getByText("not linked").first().waitFor();
  await a.getByLabel("Name of the new profile").fill("GUI copy");
  await snap(a, "a5-copy-dialog");
  await a.getByRole("button", { name: "Copy into a new profile" }).last().click();
  await a.getByText(/Copied into: GUI copy/).waitFor();
  await a.getByRole("button", { name: "Done" }).click();
  const j = JSON.parse(await cli("profiles", "--json"));
  const c = j.find((p) => p.name === "GUI copy");
  return !!c && !c.logical_id && fs.existsSync(path.join(c.path, "user.js"));
});
await step("Unlink is a visible button on each linked local profile; it asks, names the profile, and unlinks", async () => {
  await a.locator('[data-testid="unlink"]').last().click();
  await a.getByText("stops syncing with").waitFor();
  await snap(a, "a6-unlink-dialog");
  await a.getByRole("button", { name: "Unlink", exact: true }).click();
  await a.waitForFunction(() => document.querySelectorAll('[data-testid="unlink"]').length === 1);
  const j = JSON.parse(await cli("profiles", "--json"));
  return !j.some((p) => p.family === "waterfox" && p.logical_name === "Main profile");
});
await step("Link a local profile to this synced profile brings the Waterfox profile back", async () => {
  await a.getByTestId("link-existing").click();
  const sel = a.locator("dialog[open] select");
  await sel.waitFor();
  const opts = await sel.locator("option").allInnerTexts();
  await sel.selectOption({ label: opts.find((o) => o.startsWith("Waterfox")) });
  await snap(a, "a7-link-existing");
  await a.locator("dialog[open]").getByRole("button", { name: "Link", exact: true }).click();
  await a.waitForFunction(() => document.querySelectorAll('[data-testid="unlink"]').length === 2);
  return true;
});

await step("Add all to this computer lists the missing pairs, queues them, and the queue shows on every page (desktop and 390 px)", async () => {
  // unlink the Waterfox copy again so the synced profile is missing there
  const before = JSON.parse(await cli("profiles", "--json")).find((p) => p.family === "waterfox" && p.logical_name === "Main profile");
  await cli("profile", "delete", before.path, "--yes"); // the add would otherwise stop at the name already in use
  await cli("profile", "create", "--family", "waterfox", "--name", "Scratch Waterfox"); // keeps a Waterfox profile folder on this computer
  await a.goto(URL_A.replace(/#.*/, "") + "#/");
  await a.getByRole("heading", { name: "Profiles" }).waitFor();
  await a.reload();
  await a.getByTestId("add-all").waitFor();
  await a.getByTestId("add-all").click();
  const dlg = a.locator("dialog[open]");
  await dlg.getByText("Main profile").first().waitFor();
  if (!(await dlg.locator('input[type="checkbox"]').first().isChecked())) throw new Error("not ticked by default");
  await snap(a, "a6b-add-all-dialog");
  const label = await a.getByTestId("add-all-confirm").innerText();
  if (!/^Add \d+ profiles?$/.test(label)) throw new Error("button label " + label);
  await a.getByTestId("add-all-confirm").click();
  await dlg.waitFor({ state: "detached", timeout: 3000 });
  await a.getByTestId("queue-item").first().waitFor();
  await a.goto(URL_A.replace(/#.*/, "") + "#/local"); // still there on another page
  await a.getByTestId("queue").waitFor();
  await snap(a, "a6c-queue-other-page");
  await a.locator('[data-testid="queue-item"][data-state="done"]').first().waitFor({ timeout: 60000 });
  await a.getByTestId("queue-clear").click();
  const j = JSON.parse(await cli("profiles", "--json"));
  return j.some((p) => p.family === "waterfox" && p.logical_name === "Main profile");
});
await step("queue panel at 390 px phone width", async () => {
  const wf = JSON.parse(await cli("profiles", "--json")).find((p) => p.family === "waterfox" && p.logical_name === "Main profile");
  await cli("profile", "delete", wf.path, "--yes");
  const ph = await newPage({ viewport: { width: 390, height: 800 } });
  await ph.goto(await launch(URL_A));
  await ph.getByTestId("add-all").click();
  await ph.getByTestId("add-all-confirm").click();
  await ph.getByTestId("queue-item").first().waitFor();
  await snap(ph, "a6d-queue-phone");
  if ((await ph.evaluate(() => document.documentElement.scrollWidth)) > 392) throw new Error("page scrolls sideways at 390 px");
  await ph.locator('[data-testid="queue-item"][data-state="done"]').first().waitFor({ timeout: 60000 });
  await snap(ph, "a6e-queue-phone-done");
  return true;
});

console.log("##### This computer: new empty profile, delete");
await a.goto(URL_A.replace(/#.*/, "") + "#/local");
await a.getByRole("heading", { name: "This computer" }).waitFor();
await step("New empty profile: Firefox, a name, created in the browser's folder, listed after", async () => {
  await a.getByTestId("new-profile").click();
  await a.getByLabel("Name").fill("GUI empty");
  await snap(a, "a8-new-profile");
  await a.getByRole("button", { name: "Create profile" }).click();
  await a.getByText(/Created: GUI empty/).waitFor();
  await a.getByRole("button", { name: "Done" }).click();
  await a.getByText("GUI empty").first().waitFor();
  return true;
});
const empty = JSON.parse(await cli("profiles", "--json")).find((p) => p.name === "GUI empty");
await step("Delete is refused while the browser has the profile open (error in the dialog, folder kept)", async () => {
  const { spawn } = await import("node:child_process");
  const sl = spawn("sleep", ["300"]);
  fs.symlinkSync(`127.0.0.1:+${sl.pid}`, path.join(empty.path, "lock"));
  try {
    await a.getByTestId("refresh").first().click();
    const row = a.locator("tr", { hasText: "GUI empty" });
    await row.getByRole("button", { name: "Delete…" }).click();
    await a.getByText("Folder:").first().waitFor();
    await a.getByLabel(/Type/).fill("GUI empty");
    await a.getByRole("button", { name: "Move to trash and remove" }).click();
    await a.getByText(/in use|has this profile open/i).first().waitFor();
    await snap(a, "a9-delete-refused");
    await a.getByRole("button", { name: "Cancel" }).click();
    return fs.existsSync(empty.path);
  } finally {
    fs.unlinkSync(path.join(empty.path, "lock"));
    sl.kill();
  }
});
await step("Delete after closing: names profile and path, needs the typed name, moves the folder to the trash", async () => {
  await a.getByTestId("refresh").first().click();
  const row = a.locator("tr", { hasText: "GUI empty" });
  await row.getByRole("button", { name: "Delete…" }).click();
  const btn = a.getByRole("button", { name: "Move to trash and remove" });
  await a.getByText(empty.path).first().waitFor();
  const disabledBefore = await btn.isDisabled();
  await a.getByLabel(/Type/).fill("GUI empty");
  await snap(a, "a10-delete-dialog");
  await btn.click();
  await a.waitForFunction(() => !document.body.innerText.includes("GUI empty") || document.querySelector("dialog[open]") === null);
  await sleep(500);
  const trash = path.join(HOME_A, ".local/share/foxsync/trash");
  const inTrash = fs.readdirSync(trash).some((d) => d.endsWith(path.basename(empty.path)));
  return disabledBefore && !fs.existsSync(empty.path) && inTrash;
});

console.log("##### 0.6.1: trash, restore, stray folder, link an empty profile");
await step("the deleted profile is listed in the Trash section and Restore brings it back (registered again)", async () => {
  await a.getByTestId("refresh").first().click();
  await a.getByTestId("trash").waitFor();
  await snap(a, "b1-trash");
  await a.getByTestId("trash").getByTestId("restore-trash").first().click();
  // the Trash table itself has a "GUI empty" row, so wait for the restore to finish on disk instead
  let back;
  for (let i = 0; i < 60 && !back; i++) {
    back = JSON.parse(await cli("profiles", "--json")).find((p) => p.name === "GUI empty");
    if (!back) await new Promise((r) => setTimeout(r, 500));
  }
  return !!back && fs.existsSync(back.path) && /Name=GUI empty/.test(fs.readFileSync(path.join(path.dirname(back.path), "profiles.ini"), "utf8"));
});
await step("a stray folder is shown as Not registered with Re-register, and nothing registers it by itself", async () => {
  const root = path.dirname(empty.path);
  const stray = path.join(root, "pxmyorot.default-release");
  fs.mkdirSync(stray);
  fs.writeFileSync(path.join(stray, "prefs.js"), '// stray\nuser_pref("a.b", 1);\n');
  await a.getByTestId("refresh").first().click();
  const row = a.locator("tr", { hasText: "pxmyorot.default-release" });
  await row.getByText("Not registered").waitFor();
  await snap(a, "b2-stray");
  if (/pxmyorot/.test(fs.readFileSync(path.join(root, "profiles.ini"), "utf8"))) return false;
  await row.getByTestId("register-profile").click();
  await a.waitForFunction(() => !document.querySelector('[data-testid="register-profile"]'));
  return /Path=pxmyorot.default-release/.test(fs.readFileSync(path.join(root, "profiles.ini"), "utf8"));
});
await step("an empty profile can be linked: the dialog only offers a synced profile and says it will be filled", async () => {
  await cli("profile", "create", "--family", "firefox", "--name", "GUI empty2");
  await a.getByTestId("refresh").first().click();
  const row = a.locator("tr", { hasText: "GUI empty2" });
  await row.getByRole("button", { name: "Link…" }).click();
  const dlg = a.locator("dialog[open]");
  await dlg.getByTestId("empty-link-note").waitFor();
  const note = await dlg.getByTestId("empty-link-note").innerText();
  const radios = await dlg.locator('input[type="radio"]').count();
  await snap(a, "b3-link-empty");
  await dlg.getByRole("button", { name: "Link", exact: true }).click();
  await a.getByText(/filled from the synced profile and linked/).waitFor();
  const j = JSON.parse(await cli("profiles", "--json")).find((p) => p.name === "GUI empty2");
  await snap(a, "b4-linked-empty");
  return radios === 0 && /will be filled with the shared part of/.test(note) && !!j.logical_id && fs.existsSync(path.join(j.path, "user.js"));
});

console.log("##### Settings: sync schedule");
await a.goto(URL_A.replace(/#.*/, "") + "#/settings");
await a.getByTestId("sync-schedule").waitFor();
await step("the sync schedule is editable in the local GUI and saves to the account", async () => {
  await a.getByTestId("push-every").fill("5");
  await a.getByTestId("poll-every").fill("2");
  await a.getByTestId("save-schedule").click();
  await a.getByTestId("schedule-saved").waitFor();
  await snap(a, "a11-schedule");
  const out = await cli("settings");
  return /every 5 min {2}\(account setting/.test(out) && /every 2 min {2}\(account setting/.test(out);
});
await step("local GUI: 'Install updates automatically' is on by default, can be turned off for the account", async () => {
  await a.getByTestId("auto-update").waitFor();
  const before = await a.getByTestId("auto-update").isChecked();
  await a.getByTestId("auto-update").uncheck();
  await a.getByTestId("save-schedule").click();
  await a.getByTestId("schedule-saved").waitFor();
  await snap(a, "a11b-auto-update-off");
  const out = await cli("settings");
  return before && /install updates automatically: +no +\(account setting \(web app\)\)/.test(out);
});
await step("local GUI: this computer's own override (Always / Never / account) is saved locally and shown with its source", async () => {
  await a.getByTestId("device-auto-update").waitFor();
  await a.getByTestId("device-auto-update").selectOption("always");
  await a.getByText(/updates are installed automatically, set by the device's setting/).waitFor();
  await snap(a, "a11c-device-always");
  const always = /install updates automatically: +yes +\(this device's setting\)/.test(await cli("settings"));
  await a.getByTestId("device-auto-update").selectOption("never");
  await a.getByText(/updates are installed only when you choose, set by the device's setting/).waitFor();
  const never = /install updates automatically: +no +\(this device's setting\)/.test(await cli("settings"));
  await a.getByTestId("device-auto-update").selectOption("account");
  await a.getByText(/updates are installed only when you choose, set by the account setting from the web app/).waitFor();
  return always && never;
});
const untilSettings = async (re) => {
  for (let i = 0; i < 50; i++) {
    if (re.test(await cli("settings"))) return true;
    await new Promise((r) => setTimeout(r, 200));
  }
  return false;
};
await step("local GUI: Settings offers no channel choice (the server decides); the Updates card says which channel the computer follows", async () => {
  const none = (await a.getByTestId("account-channel").count()) === 0 && (await a.getByTestId("device-channel").count()) === 0;
  await a.getByTestId("channel-now").waitFor();
  const text = await a.getByTestId("channel-now").innerText();
  await snap(a, "a11d-channel-text");
  return none && /(main|beta) \((server|set for this account by the administrator)\)|not known yet|locked by the administrator/.test(text);
});
await step("local GUI: no update waiting, so no Install button", async () => (await a.getByTestId("install-update").count()) === 0);

console.log("##### web app (remote mode)");
const w = await newPage({ extraHTTPHeaders: { "X-Dev-Email": USER } });
await w.goto(SERVER + "/app/");
await w.getByRole("heading", { name: "Profiles" }).waitFor();
await step("web: Refresh button + Updated stamp, per-card 'Last synced ... by ...'", async () => {
  await w.getByTestId("updated-stamp").first().waitFor();
  await w.getByTestId("toggle-all").or(w.locator("button.ptoggle")).first().click();
  await w.waitForFunction(() => /Updated \d\d:\d\d:\d\d/.test(document.querySelector('[data-testid="updated-stamp"]')?.textContent ?? ""));
  const line = await w.getByTestId("head-line").first().innerText();
  return /Last synced \d\d:\d\d by machine-[AB]/.test(line);
});
await step("web: Ask my computers to sync shows which computers have synced since", async () => {
  await w.getByTestId("ask-sync").click();
  await w.getByTestId("ask-status").waitFor();
  await snap(w, "w1-asked");
  // both devices run a daemon: wait until the page says everyone has synced
  await w.waitForFunction(() => /(\d) of \1 have synced since/.test(document.querySelector('[data-testid="ask-status"]')?.textContent ?? ""), null, { timeout: 60_000 });
  await snap(w, "w2-all-synced");
  return true;
});
await step("web: asking again at once is refused with a clear message", async () => {
  await w.getByTestId("ask-sync").click();
  await w.getByText(/asked a moment ago/i).waitFor();
  return true;
});
await step("web: Devices lists 'Last synced' per computer", async () => {
  await w.goto(SERVER + "/app/#/devices");
  await w.getByTestId("last-synced-machine-A").waitFor();
  const t = await w.getByTestId("last-synced-machine-A").innerText();
  await snap(w, "w3-devices");
  return /\(\d\d:\d\d\)/.test(t);
});
await step("web: the sync schedule shows the values saved from the local GUI and can pause everything", async () => {
  await w.goto(SERVER + "/app/#/settings");
  await w.getByTestId("sync-schedule").waitFor();
  await w.waitForFunction(() => document.querySelector('[data-testid="push-every"]')?.value === "5");
  const poll = await w.getByTestId("poll-every").inputValue();
  await w.getByTestId("pause-all").check();
  await w.getByTestId("save-schedule").click();
  await w.getByTestId("schedule-saved").waitFor();
  await snap(w, "w4-schedule-paused");
  const out = await cli("settings");
  const paused = /paused \(account\): +yes/.test(out);
  await w.getByTestId("pause-all").uncheck();
  await w.getByTestId("save-schedule").click();
  await sleep(800);
  return poll === "2" && paused && /paused \(account\): +no/.test(await cli("settings"));
});
await step("web: the account's 'Install updates automatically' shows the value saved from the local GUI and can be turned back on", async () => {
  await w.goto(SERVER + "/app/#/settings");
  await w.getByTestId("auto-update").waitFor();
  await w.waitForFunction(() => document.querySelector('[data-testid="auto-update"]')?.checked === false);
  await snap(w, "w5-auto-update-off");
  const noDeviceBlock = (await w.getByTestId("device-auto-update").count()) === 0; // a computer's own override is local-only
  await w.getByTestId("auto-update").check();
  await w.getByTestId("save-schedule").click();
  await w.getByTestId("schedule-saved").waitFor();
  return noDeviceBlock && /install updates automatically: +yes +\(account setting \(web app\)\)/.test(await cli("settings"));
});

await step("web: the user's Settings has no channel select; an administrator sets the server channel (Admin > Updates) and, for testing, one account's channel (Admin > Accounts)", async () => {
  await w.goto(SERVER + "/app/#/settings");
  await w.getByTestId("save-schedule").waitFor();
  const noUserChoice = (await w.getByTestId("account-channel").count()) === 0 && (await w.getByTestId("device-channel").count()) === 0;
  // server channel
  await w.goto(SERVER + "/app/#/admin/updates");
  await w.getByTestId("server-channel").waitFor();
  const dflt = (await w.getByTestId("server-channel").innerText()) === "main";
  await w.getByTestId("server-channel-pick").selectOption("beta");
  await w.getByTestId("server-channel-save").click();
  await w.getByTestId("server-channel").getByText("beta").waitFor();
  const viaCli = /server channel: +beta/.test(await cli("update-target"));
  await snap(w, "w6-server-channel");
  // one account
  await w.goto(SERVER + "/app/#/admin/accounts");
  await w.getByTestId("account-row").first().locator("a.stretch").click();
  await w.getByTestId("account-channel-pick").waitFor();
  await w.getByTestId("account-channel-pick").selectOption("main");
  await w.getByTestId("account-channel-save").click();
  await w.getByTestId("account-channel-now").getByText(/Set for this account by the administrator: main/).waitFor();
  await snap(w, "w6-account-channel");
  await w.goto(SERVER + "/app/#/admin/accounts");
  await w.getByTestId("account-channel-cell").first().waitFor();
  const listed = (await w.getByTestId("account-channel-cell").allInnerTexts()).some((t) => /main/.test(t));
  await w.getByTestId("account-row").first().locator("a.stretch").click();
  await w.getByTestId("account-channel-pick").selectOption("");
  await w.getByTestId("account-channel-save").click();
  await w.getByTestId("account-channel-now").getByText(/Follows the server/).waitFor();
  // back to main
  await w.goto(SERVER + "/app/#/admin/updates");
  await w.getByTestId("server-channel-pick").selectOption("main");
  await w.getByTestId("server-channel-save").click();
  await w.getByTestId("server-channel").getByText("main").waitFor();
  const back = /server channel: +main/.test(await cli("update-target"));
  return noUserChoice && dflt && viaCli && listed && back;
});

await step("web admin: Backup retention previews edits live (nothing written), confirms with the removal count, saves, and offers Run cleanup now", async () => {
  await w.goto(SERVER + "/app/#/admin/retention");
  await w.getByTestId("ret-default").waitFor();
  await w.getByTestId("ret-preview").first().waitFor();
  const before = await w.getByTestId("ret-account").count();
  if (before < 1) return false;
  const saveDisabled = await w.getByTestId("ret-save").isDisabled();
  // edit: keep only the newest snapshot of every group; the preview endpoint is asked again and the bar is redrawn
  const asked = w.waitForResponse((r) => r.url().includes("/admin/retention/preview") && (r.request().postData() ?? "").includes('"keep_last":1,'));
  for (const k of ["keep_hourly", "keep_daily", "keep_weekly", "keep_monthly", "keep_yearly"]) await w.getByTestId("ret-def-" + k).fill("0");
  await w.getByTestId("ret-def-keep_last").fill("1");
  const pv = await (await asked).json();
  await w.getByTestId("ret-freed").first().waitFor();
  const label = await w.locator(".retbar").first().getAttribute("aria-label");
  const fullBy = await w.getByTestId("ret-full-by").first().innerText();
  await snap(w, "w6-retention-preview");
  // the cleanup button is a visible control and asks for a confirmation before doing anything
  await w.locator('[data-testid^="ret-cleanup-"]').first().click();
  await w.getByText("This prunes the account").waitFor();
  await w.getByRole("button", { name: "Cancel" }).click();
  // save: the dialog says how much the next nightly run removes
  await w.getByTestId("ret-save").click();
  const txt = await w.getByTestId("ret-confirm-text").innerText();
  await snap(w, "w7-retention-confirm");
  await w.getByRole("button", { name: "Save", exact: true }).click();
  await w.waitForFunction(() => document.querySelector('[data-testid="ret-save"]')?.disabled === true);
  await w.goto(SERVER + "/app/#/admin/retention");
  await w.reload();
  await w.getByTestId("ret-default").waitFor();
  await w.waitForFunction(() => document.querySelector('[data-testid="ret-def-keep_last"]')?.value === "1");
  // put the defaults back so later scenarios see the built-in policy
  for (const [k, v] of [["keep_last", "10"], ["keep_hourly", "24"], ["keep_daily", "14"], ["keep_weekly", "8"], ["keep_monthly", "12"], ["keep_yearly", "2"]]) await w.getByTestId("ret-def-" + k).fill(v);
  await w.getByTestId("ret-save").click();
  await w.getByTestId("ret-confirm-text").waitFor();
  await w.getByRole("button", { name: "Save", exact: true }).click();
  await w.waitForFunction(() => document.querySelector('[data-testid="ret-save"]')?.disabled === true);
  return saveDisabled && Array.isArray(pv.accounts) && /Current data .*would be freed/.test(label ?? "") && /full by|Not expected to fill up/.test(fullBy) && /will remove .*snapshot/.test(txt);
});

await browser.close();
console.log(`== ${pass} passed, ${fail} failed`);
process.exit(fail ? 1 : 0);
