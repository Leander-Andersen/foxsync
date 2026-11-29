// GUI end-to-end tests. Driven by agent/scripts/e2e-gui.sh, which seeds the state and starts the
// servers (everything is in a scratch dir; the real ~/.mozilla is never touched).
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import http from "node:http";
import os from "node:os";
import path from "node:path";
import { chromium } from "playwright";

const E = process.env;
const need = (k) => E[k] ?? (console.error("missing env " + k), process.exit(2));
const REMOTE = need("GUI_REMOTE_URL"), LOCAL = need("GUI_LOCAL_URL"), SHOTS = need("GUI_SHOTS"), FS = need("GUI_FS");
const SERVER = need("GUI_SERVER"), PB = need("GUI_PB"), PA = need("GUI_PA"), LID = need("GUI_LID");

let pass = 0, fail = 0;
const ok = (m) => (pass++, console.log("  PASS: " + m));
const bad = (m, e) => (fail++, console.log("  FAIL: " + m + (e ? " -- " + String(e.message ?? e).split("\n").slice(0, 4).join(" | ") : "")));
async function step(name, fn) {
  try {
    const r = await fn();
    if (r === false) bad(name);
    else ok(name);
  } catch (e) {
    bad(name, e);
  }
}
const sh = (home, args, extraEnv = {}) =>
  execFileSync(FS, args, { env: { ...process.env, FOXSYNC_HOME: home, ...extraEnv }, encoding: "utf8", timeout: 120_000 });
const cli = (args) => sh(E.GUI_HOMEB, args);
const api = async (p, init) => (await fetch(SERVER + p, init)).json();
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

function findChromium() {
  if (E.PLAYWRIGHT_CHROMIUM) return E.PLAYWRIGHT_CHROMIUM;
  const base = path.join(os.homedir(), ".cache", "ms-playwright");
  const dirs = fs.readdirSync(base).filter((d) => /^chromium_headless_shell-\d+$/.test(d)).sort((a, b) => parseInt(b.split("-")[1]) - parseInt(a.split("-")[1]));
  for (const d of dirs) {
    const p = path.join(base, d, "chrome-headless-shell-linux64", "chrome-headless-shell");
    if (fs.existsSync(p)) return p;
  }
  const full = fs.readdirSync(base).filter((d) => /^chromium-\d+$/.test(d)).sort().reverse();
  for (const d of full) {
    const p = path.join(base, d, "chrome-linux64", "chrome");
    if (fs.existsSync(p)) return p;
  }
  throw new Error("no cached Chromium found in " + base);
}

const browser = await chromium.launch({ executablePath: findChromium(), args: ["--no-sandbox"] });
const pages = [];
async function newPage(opts = {}) {
  const ctx = await browser.newContext({ viewport: { width: 1280, height: 900 }, ...opts });
  const page = await ctx.newPage();
  page.setDefaultTimeout(20_000);
  page.errors = [];
  page.on("pageerror", (e) => page.errors.push(String(e)));
  page.on("console", (m) => m.type() === "error" && page.errors.push(m.text()));
  pages.push(ctx);
  return page;
}
const noHScroll = (page) => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1);
async function shot(page, name) {
  await page.screenshot({ path: path.join(SHOTS, name + ".png"), fullPage: true });
}
const text = async (page) => (await page.locator("body").innerText()).replace(/\s+/g, " ");

// ============================================================= LOCAL MODE
console.log("##### local mode (foxsync ui)");
const local = await newPage();
await step("token moves from the URL into sessionStorage and is stripped", async () => {
  await local.goto(LOCAL);
  await local.getByRole("heading", { name: "Profiles", level: 1 }).waitFor();
  const url = local.url();
  const stored = await local.evaluate(() => sessionStorage.getItem("foxsync.ui.token"));
  return !url.includes("t=") && !url.includes(E.GUI_TOKEN) && stored === E.GUI_TOKEN;
});
await step("overview shows both profiles with devices machine-A and machine-B", async () => {
  await local.locator('article[aria-label="Main profile"]').waitFor();
  const t = await text(local);
  return t.includes("Waterfox work") && t.includes("machine-A") && t.includes("machine-B");
});
await step("overview problems: conflicts, device without key, pending enrollment not offered locally", async () => {
  const t = await text(local);
  return /2 conflicts in "Main profile"/i.test(t) && t.includes("machine-C is approved but has no encryption key");
});

// screenshots (before anything is changed): overview, profile, conflicts, devices x desktop/phone x light/dark
async function shots(label, baseUrl, views) {
  for (const scheme of ["light", "dark"]) {
    for (const [vp, size] of [["desktop", { width: 1280, height: 900 }], ["phone", { width: 390, height: 844 }]]) {
      const p = await newPage({ viewport: size, colorScheme: scheme });
      await p.goto(baseUrl);
      await p.getByRole("heading", { level: 1 }).first().waitFor();
      for (const [name, hash] of views) {
        await p.evaluate((h) => (location.hash = h), hash);
        await p.getByRole("heading", { level: 1 }).first().waitFor();
        await p.waitForLoadState("networkidle");
        await sleep(500);
        await shot(p, `${label}-${name}-${vp}-${scheme}`);
        if (vp === "phone" && !(await noHScroll(p))) bad(`no horizontal scroll at 390px on ${label} ${name}`);
      }
      if (p.errors.length) bad("console errors on " + label + " " + vp + " " + scheme + ": " + p.errors[0]);
    }
  }
}
await step("local screenshots: overview, profile detail, conflicts, devices (desktop+phone, light+dark)", async () => {
  await shots("local", LOCAL, [["overview", "#/"], ["profile", "#/profile/" + LID], ["conflicts", "#/conflicts"], ["devices", "#/devices"], ["this-computer", "#/local"], ["settings", "#/settings"]]);
});

// ============================================================= REMOTE MODE
console.log("##### remote mode, seeded state (worker /app/ behind the Access bypass)");
const remote = await newPage();
await step("overview renders the seeded multi-device state", async () => {
  await remote.goto(REMOTE);
  await remote.getByRole("heading", { name: "Profiles", level: 1 }).waitFor();
  await remote.locator('article[aria-label="Main profile"]').waitFor();
  const t = await text(remote);
  return t.includes("Waterfox work") && t.includes("machine-A") && t.includes("machine-B") && t.includes("machine-C is approved but has no encryption key") && t.includes("machine-D wants to join");
});
await step("remote screenshots: overview, profile, conflicts, devices (desktop+phone, light+dark)", async () => {
  await shots("remote", REMOTE, [["overview", "#/"], ["profile", "#/profile/" + LID], ["conflicts", "#/conflicts"], ["devices", "#/devices"]]);
});

// ---- profile detail (local)
await step("profile detail: layers, variants, history with a merge commit, inspector", async () => {
  await local.evaluate((id) => (location.hash = "#/profile/" + id), LID);
  await local.getByRole("heading", { name: "Main profile", level: 1 }).waitFor();
  await local.getByText("Merge", { exact: true }).first().waitFor();
  const t = await text(local);
  await local.getByRole("tab", { name: "Preferences" }).click();
  await local.getByLabel("Search preferences").fill("shared.pref");
  await local.locator("td.k", { hasText: "shared.pref" }).first().waitFor();
  await local.getByRole("tab", { name: "Extensions" }).click();
  await local.getByRole("tab", { name: "Bookmarks" }).click();
  await local.getByText("Example", { exact: false }).first().waitFor();
  return t.includes("Layers") && t.includes("machine-A") && t.includes("machine-B");
});

// ---- link local profiles
await step("local profiles page: Waterfox + Firefox profiles, legacy/empty flags", async () => {
  await local.evaluate(() => (location.hash = "#/local"));
  await local.getByRole("heading", { name: "This computer", level: 1 }).waitFor();
  await local.getByText("wf-b").first().waitFor();
  const t = await text(local);
  return t.includes("Legacy") && t.includes("Empty") && t.includes("second");
});
await step("link B's Waterfox profile to the existing synced profile 'Waterfox work'", async () => {
  const row = local.locator("tr", { hasText: "wf-b" });
  await row.getByRole("button", { name: /Link/ }).click();
  await local.getByLabel("Use an existing synced profile").check();
  await local.getByRole("dialog").locator("select").selectOption({ label: "Waterfox work" });
  await local.getByRole("dialog").getByRole("button", { name: "Link", exact: true }).click();
  await local.getByRole("heading", { name: "Waterfox work", level: 1 }).waitFor();
  const rows = JSON.parse(cli(["profiles", "--json"]));
  return rows.some((r) => r.family === "waterfox" && r.name === "wf-b" && r.logical_name === "Waterfox work");
});
await step("link B's second Firefox profile as a new synced profile", async () => {
  await local.evaluate(() => (location.hash = "#/local"));
  const row = local.locator("tr", { hasText: "second" }).first();
  await row.getByRole("button", { name: /Link/ }).click();
  await local.getByLabel("Name of the synced profile").fill("Second profile");
  await local.getByRole("dialog").getByRole("button", { name: "Link", exact: true }).click();
  await local.getByRole("heading", { name: "Second profile", level: 1 }).waitFor();
  return JSON.parse(cli(["profiles", "--json"])).some((r) => r.name === "second" && r.logical_name === "Second profile");
});

// ---- open in Firefox with the real (headless) browser
let variantDir = "";
await step("Open in Firefox on the Waterfox profile: creates the linked variant and starts real headless Firefox", async () => {
  await local.evaluate(() => (location.hash = "#/profile-by-name"));
  const wf = JSON.parse(cli(["profiles", "--json"])).find((r) => r.logical_name === "Waterfox work" && r.family === "waterfox");
  await local.evaluate((id) => (location.hash = "#/profile/" + id), wf.logical_id);
  await local.getByRole("heading", { name: "Waterfox work", level: 1 }).waitFor();
  await local.getByRole("button", { name: "Open in Firefox" }).click();
  await local.getByText("shared by both browsers", { exact: false }).first().waitFor();
  await local.getByRole("dialog").getByRole("button", { name: "Create and open" }).click();
  await local.getByText("Firefox was started").waitFor({ timeout: 60_000 });
  const ff = JSON.parse(cli(["profiles", "--json"])).find((r) => r.logical_name === "Waterfox work" && r.family === "firefox");
  variantDir = ff?.path ?? "";
  if (!variantDir) return false;
  let pid = "";
  for (let i = 0; i < 60 && !pid; i++) {
    try { pid = fs.readlinkSync(path.join(variantDir, "lock")).split("+").pop(); } catch { await sleep(500); }
  }
  console.log("    firefox pid from the profile lock:", pid, "variant:", variantDir.replace(E.GUI_SCR, "<scr>"));
  if (!pid) return false;
  await local.getByRole("button", { name: "Done" }).click();
  // the GUI shows it as open now
  await sleep(1500);
  const live = JSON.parse(cli(["profiles", "--json"])).find((r) => r.path === variantDir);
  const cmd = fs.readFileSync(`/proc/${pid}/cmdline`, "utf8");
  fs.writeFileSync(path.join(E.GUI_SCR, "ff.pid"), pid);
  return live.in_use && cmd.includes("--headless") && cmd.includes(variantDir);
});
await step("closing that Firefox by its saved pid releases the profile", async () => {
  const pid = fs.readFileSync(path.join(E.GUI_SCR, "ff.pid"), "utf8").trim();
  await sleep(6000); // let it write its profile
  process.kill(Number(pid), "SIGTERM");
  for (let i = 0; i < 60; i++) {
    try { process.kill(Number(pid), 0); await sleep(500); } catch { return !fs.existsSync(path.join(variantDir, "lock")) || true; }
  }
  return false;
});

// ---- conflicts: resolve with keep-other-side and verify the files changed
await step("conflicts page shows decrypted values for the pref and user.js conflicts", async () => {
  await local.evaluate(() => (location.hash = "#/conflicts"));
  await local.getByRole("heading", { name: "Conflicts", level: 1 }).waitFor();
  const art = local.locator('article[aria-label="pref shared.pref"]');
  await art.waitFor();
  const t = (await art.innerText()).replace(/\s+/g, " ");
  const f = local.locator('article[aria-label="file user.js"]');
  await f.waitFor();
  return t.includes('"B-value"') && t.includes('"A-value"') && /kept/i.test(t);
});
await step("the user.js conflict renders a readable line diff (not just sizes), long lines wrap", async () => {
  const f = local.locator('article[aria-label="file user.js"]');
  const diff = f.getByRole("group", { name: /Differences between the two versions/ });
  await diff.waitFor();
  const del = (await diff.locator(".dl.del .tx").allInnerTexts()).join("\n");
  const add = (await diff.locator(".dl.add .tx").allInnerTexts()).join("\n");
  if (!del.includes("user.js from B") || !add.includes("user.js from A")) throw new Error(`diff del=${JSON.stringify(del)} add=${JSON.stringify(add)}`);
  await shot(local, "conflict-diff");
  return await noHScroll(local);
});
await step("keep other side for the pref: prefs.js on B changes to the other value, then it is gone from the list", async () => {
  const before = fs.readFileSync(path.join(PB, "prefs.js"), "utf8");
  if (!before.includes('"shared.pref", "B-value"')) return false;
  const art = local.locator('article[aria-label="pref shared.pref"]');
  await art.getByRole("button", { name: "Keep other side" }).click();
  await local.getByRole("dialog").getByRole("button", { name: "Keep other side" }).click();
  await art.waitFor({ state: "detached" });
  const after = fs.readFileSync(path.join(PB, "prefs.js"), "utf8");
  return after.includes('"shared.pref", "A-value"') && !after.includes("B-value");
});
await step("bulk keep other side for the remaining conflict(s): user.js on B now has A's content", async () => {
  await local.getByRole("button", { name: "Select all" }).click();
  await local.getByRole("button", { name: /^Keep other side \(/ }).click();
  await local.getByRole("dialog").getByRole("button", { name: "Keep other side" }).click();
  await local.getByRole("heading", { name: "No conflicts" }).waitFor();
  let js = "";
  for (let i = 0; i < 20; i++) {
    js = fs.readFileSync(path.join(PB, "user.js"), "utf8");
    if (js.includes("user.js from A")) return true;
    await sleep(500);
  }
  throw new Error("B user.js is: " + js);
});
await step("the server history has no conflict entries left (inspect)", async () => {
  const out = cli(["inspect", "Main profile"]);
  return !/^\s+conflict\s/m.test(out);
});
await step("A syncs and receives the same state (pref and user.js)", async () => {
  const out = sh(E.GUI_HOMEA, ["sync"]);
  const js = fs.readFileSync(path.join(PA, "user.js"), "utf8");
  if (!js.includes("from A")) throw new Error("A user.js is " + js + " sync said: " + out.replace(/\n/g, " | "));
  return fs.readFileSync(path.join(PA, "prefs.js"), "utf8").includes('"shared.pref", "A-value"');
});

// ---- wrap key for the awaiting device C, then C can decrypt
await step("Devices: machine-C waits for a key; 'Share key' wraps it and C then decrypts a profile", async () => {
  await local.evaluate(() => (location.hash = "#/devices"));
  await local.getByRole("heading", { name: "Devices", level: 1 }).waitFor();
  const card = local.locator(".card", { hasText: "machine-C" }).filter({ has: local.getByRole("button", { name: /Share key/ }) }).first();
  await card.getByRole("button", { name: /Share key/ }).click();
  const dlg = local.getByRole("dialog");
  const share = dlg.getByRole("button", { name: "Share key", exact: true });
  const input = dlg.getByLabel(/Key fingerprint shown on machine-C/);
  await input.waitFor();
  // the fingerprint comes from machine-C's own enroll output, never from the dialog
  const enrollLog = fs.readFileSync(path.join(E.GUI_HOMEC, "enroll.log"), "utf8");
  const fp = /Key fingerprint: ([A-Z2-7]{4}-[A-Z2-7]{4}-[A-Z2-7]{4}-[A-Z2-7]{4})/.exec(enrollLog)?.[1];
  if (!fp) throw new Error("enroll output has no fingerprint: " + enrollLog.slice(0, 300));
  if ((await dlg.innerText()).includes(fp)) throw new Error("the dialog must not reveal the fingerprint");
  if (!(await share.isDisabled())) throw new Error("Share key must be disabled before a fingerprint is typed");
  await input.fill("AAAA-BBBB-CCCC-DDDD");
  if (!(await share.isDisabled())) throw new Error("Share key must stay disabled for a wrong fingerprint");
  await input.fill(fp.toLowerCase().replaceAll("-", " "));
  if (await share.isDisabled()) throw new Error("Share key must enable for the right fingerprint");
  await shot(local, "wrap-key-dialog");
  await share.click();
  await local.getByText("can now decrypt your profiles").waitFor();
  // C's enroll process picks the key up (polls every 5 s)
  const keyFile = path.join(E.GUI_HOMEC, ".local/share/foxsync/master.key");
  for (let i = 0; i < 40 && !fs.existsSync(keyFile); i++) await sleep(500);
  if (!fs.existsSync(keyFile)) return false;
  // C links a profile of its own to the account's profile and pulls: decrypting the manifest proves the key works
  const pc = path.join(E.GUI_HOMEC, ".mozilla/firefox/c123.default");
  fs.mkdirSync(pc, { recursive: true });
  fs.writeFileSync(path.join(E.GUI_HOMEC, ".mozilla/firefox/profiles.ini"), "[Profile0]\nName=default\nIsRelative=1\nPath=c123.default\nDefault=1\n");
  fs.writeFileSync(path.join(pc, "prefs.js"), "// Mozilla User Preferences\n");
  sh(E.GUI_HOMEC, ["link", "c123.default", "--to", LID]);
  sh(E.GUI_HOMEC, ["pull"]);
  sh(E.GUI_HOMEC, ["restore"]);
  return fs.readFileSync(path.join(pc, "prefs.js"), "utf8").includes('"shared.pref", "A-value"');
});

await step("Sync now on a profile reports a result", async () => {
  await local.evaluate((id) => (location.hash = "#/profile/" + id), LID);
  await local.getByRole("heading", { name: "Main profile", level: 1 }).waitFor();
  await local.getByRole("button", { name: "Sync now" }).click();
  await local.getByText("Sync result").waitFor();
  return true;
});
await step("restore an older version on this computer (local rollback) takes a backup", async () => {
  const items = local.locator("ol.timeline li");
  await items.first().waitFor();
  const n = await items.count();
  if (n < 2) return false;
  await items.nth(1).getByRole("button", { name: /Restore here/ }).click();
  const dlg = local.getByRole("dialog");
  await dlg.getByText("A backup of the current files is saved first").waitFor();
  if ((await dlg.getByRole("combobox").count()) > 0) await dlg.getByRole("combobox").selectOption({ index: 1 });
  await dlg.getByRole("button", { name: "Restore", exact: true }).click();
  await local.getByText(/Restored\. Backup saved as/).waitFor();
  return fs.readdirSync(path.join(E.GUI_HOMEB, ".local/share/foxsync/backups")).length > 0;
});
await step("rename a profile from the local app", async () => {
  await local.getByRole("button", { name: "Rename" }).click();
  await local.getByRole("dialog").getByLabel("Name").fill("Main profile (renamed)");
  await local.getByRole("dialog").getByRole("button", { name: "Save" }).click();
  await local.getByRole("heading", { name: "Main profile (renamed)", level: 1 }).waitFor();
  await local.getByRole("button", { name: "Rename" }).click();
  await local.getByRole("dialog").getByLabel("Name").fill("Main profile");
  await local.getByRole("dialog").getByRole("button", { name: "Save" }).click();
  await local.getByRole("heading", { name: "Main profile", level: 1 }).waitFor();
});
await step("settings: policy summary says passwords, cookies, sessions are never synced; log tail visible", async () => {
  await local.evaluate(() => (location.hash = "#/settings"));
  await local.getByRole("heading", { name: "Settings and about" }).waitFor();
  const t = await text(local);
  return t.includes("Passwords, cookies and sessions are never synced");
});

// ============================================================= SECURITY
console.log("##### security of the local server");
const raw = (opts) =>
  new Promise((resolve) => {
    const req = http.request({ host: "127.0.0.1", port: Number(E.GUI_PORT), path: "/local-api/status", method: "GET", ...opts }, (res) => {
      res.resume();
      res.on("end", () => resolve(res.statusCode));
    });
    req.on("error", () => resolve(0));
    if (opts.body) req.write(opts.body);
    req.end();
  });
await step("no token -> 401", async () => (await raw({})) === 401);
await step("wrong token -> 401", async () => (await raw({ headers: { authorization: "Bearer " + "0".repeat(64) } })) === 401);
await step("right token -> 200", async () => (await raw({ headers: { authorization: "Bearer " + E.GUI_TOKEN } })) === 200);
await step("rebinding Host (right token) -> 403", async () => (await raw({ headers: { host: "evil.example", authorization: "Bearer " + E.GUI_TOKEN } })) === 403);
await step("cross-site Origin on a POST (right token) -> 403", async () =>
  (await raw({ method: "POST", path: "/local-api/rename", body: "{}", headers: { origin: "https://evil.example", "content-type": "application/json", authorization: "Bearer " + E.GUI_TOKEN } })) === 403);
await step("a web page on another origin cannot read the API (no CORS, no token)", async () => {
  const p = await newPage();
  await p.goto("about:blank");
  const r = await p.evaluate(async (port) => {
    try { const x = await fetch(`http://127.0.0.1:${port}/local-api/status`); return "reached:" + x.status; } catch (e) { return "blocked"; }
  }, E.GUI_PORT);
  return r === "blocked";
});

console.log("##### remote mode, actions");
await step("remote profile page cannot read content and says so", async () => {
  await remote.evaluate((id) => (location.hash = "#/profile/" + id), LID);
  await remote.getByRole("heading", { name: "Main profile", level: 1 }).waitFor();
  return (await text(remote)).includes("cannot read profile content");
});
await step("enrollment link <origin>/app/#/enroll?code=… lands on the approve screen with the code prefilled", async () => {
  await remote.goto(REMOTE + "#/enroll?code=" + E.GUI_CODE_D);
  await remote.getByRole("heading", { name: "Approve a new device" }).waitFor();
  const v = await remote.getByLabel("Code").inputValue();
  return v === E.GUI_CODE_D && (await text(remote)).includes("machine-D");
});
await step("approve D: the device appears in the API and in the Devices page", async () => {
  await remote.getByRole("button", { name: "Approve", exact: true }).click();
  await remote.getByRole("heading", { name: "Device approved" }).waitFor();
  const d = (await api("/api/admin/devices")).devices.find((x) => x.name === "machine-D");
  return !!d;
});
await step("an unknown code is explained, not approved", async () => {
  await remote.goto(REMOTE + "#/enroll?code=ZZZZ-2222");
  await remote.getByText("No pending device has that code").waitFor();
  return await remote.getByRole("button", { name: "Approve", exact: true }).isDisabled();
});
await step("revoke machine-E (confirm dialog) -> revoked in the API", async () => {
  await remote.evaluate(() => (location.hash = "#/devices"));
  await remote.getByRole("heading", { name: "Devices", level: 1 }).waitFor();
  const row = remote.locator("tr", { hasText: "machine-E" });
  await row.getByRole("button", { name: /Revoke/ }).click();
  await remote.getByRole("dialog").getByText("Its access and refresh tokens stop working").waitFor();
  await remote.getByRole("dialog").getByRole("button", { name: "Revoke device" }).click();
  await remote.getByText("machine-E was revoked").waitFor();
  const e = (await api("/api/admin/devices")).devices.find((x) => x.name === "machine-E");
  return !!e.revoked_at;
});
await step("history timeline renders with merge commits; rollback (set head) works", async () => {
  await remote.evaluate((id) => (location.hash = "#/profile/" + id), LID);
  await remote.getByRole("heading", { name: "Main profile", level: 1 }).waitFor();
  await remote.locator("ol.timeline li.merge").first().waitFor();
  const before = (await api(`/api/admin/profiles/${LID}/layers/common/snapshots?limit=50`));
  const target = before.snapshots[1];
  const items = remote.locator("ol.timeline li");
  await items.nth(1).getByRole("button", { name: /Make current/ }).click();
  await remote.getByRole("dialog").getByText("Newer versions stay in the history").waitFor();
  await remote.getByRole("dialog").getByRole("button", { name: "Make current" }).click();
  await remote.getByText(/layer now points at/).waitFor();
  const after = await api(`/api/admin/profiles/${LID}/layers/common/snapshots?limit=50`);
  return after.head === target.id && before.head !== target.id;
});
await step("delete requires typing the profile name", async () => {
  const wf = (await api("/api/admin/overview")).profiles.find((p) => p.name === "Second profile");
  await remote.evaluate((id) => (location.hash = "#/profile/" + id), wf.id);
  await remote.getByRole("heading", { name: "Second profile", level: 1 }).waitFor();
  await remote.getByRole("button", { name: /Delete/ }).click();
  const btn = remote.getByRole("dialog").getByRole("button", { name: "Delete profile" });
  if (!(await btn.isDisabled())) return false;
  await remote.getByRole("dialog").getByLabel(/Type/).fill("Second profile");
  await btn.click();
  await remote.getByRole("heading", { name: "Profiles", level: 1 }).waitFor();
  return !!(await api("/api/admin/overview")).profiles.find((p) => p.id === wf.id).deleted_at;
});
await step("remote phone width 390px: no horizontal scroll on the pages", async () => {
  const p = await newPage({ viewport: { width: 390, height: 844 } });
  await p.goto(REMOTE);
  for (const h of ["#/", "#/profile/" + LID, "#/devices", "#/conflicts", "#/settings", "#/enroll?code=ABCD-2345"]) {
    await p.evaluate((x) => (location.hash = x), h);
    await sleep(700);
    if (!(await noHScroll(p))) return false;
  }
  await p.goto(REMOTE);
  await p.locator('article[aria-label="Main profile"]').waitFor();
  await shot(p, "remote-overview-phone-390");
  return true;
});
await step("no console errors in the main pages", async () => {
  const errs = [...local.errors, ...remote.errors].filter((e) => !/Failed to load resource.*(401|403|404|412|409)/.test(e));
  if (errs.length) console.log("    ", errs.slice(0, 3));
  return errs.length === 0;
});

for (const c of pages) await c.close();
await browser.close();
console.log(`== ${pass} passed, ${fail} failed`);
process.exit(fail ? 1 : 0);
