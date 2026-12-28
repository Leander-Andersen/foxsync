// The pages people see every day (overview, a profile and its earlier versions, conflicts, settings, account): the
// built page in headless Chromium, the website's and the local app's API answered by this script. Driven by
// agent/scripts/e2e-daily-pages.sh.
//   DAILY_SHOTS=<dir> node tests/daily.mjs      (needs a built ui/dist)
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import { pic } from "./icons.mjs";

const DIST = fileURLToPath(new URL("../dist/", import.meta.url));
const SHOTS = process.env.DAILY_SHOTS ?? (console.error("missing env DAILY_SHOTS"), process.exit(2));
fs.mkdirSync(SHOTS, { recursive: true });
const ORIGIN = "http://daily.test";

let pass = 0, fail = 0;
async function step(name, fn) {
  try {
    if ((await fn()) === false) throw new Error("false");
    pass++;
    console.log("  PASS: " + name);
  } catch (e) {
    fail++;
    console.log("  FAIL: " + name + " -- " + String(e.message ?? e).split("\n").slice(0, 4).join(" | "));
  }
}
function findChromium() {
  if (process.env.PLAYWRIGHT_CHROMIUM) return process.env.PLAYWRIGHT_CHROMIUM;
  const base = path.join(os.homedir(), ".cache", "ms-playwright");
  const dirs = fs.readdirSync(base).filter((d) => /^chromium_headless_shell-\d+$/.test(d)).sort((a, b) => parseInt(b.split("-")[1]) - parseInt(a.split("-")[1]));
  for (const d of dirs) {
    const p = path.join(base, d, "chrome-headless-shell-linux64", "chrome-headless-shell");
    if (fs.existsSync(p)) return p;
  }
  throw new Error("no cached headless Chromium in " + base);
}

// ---- the account the page sees ----
const NOW = Date.now(), MIN = 60_000, DAY = 86_400_000;
const NAMES = ["Work", "Private", "School", "Shop", "Banking", "Travel", "Family", "Photo club", "Test bench", "Volunteer work for the neighbourhood", "Music", "Archive"];
const COMPUTERS = ["desktop", "laptop", "shop-computer", "kitchen-computer", "DESKTOP-WORKSHOP-01"];
const layer = (on) => (on ? { head: "a".repeat(64), last_commit_at: NOW - 2 * MIN, last_commit_device_id: "d-laptop", size: 1000, commits: 41 } : { head: null, last_commit_at: null, size: null, commits: 0 });
const profile = (i, extra = {}) => ({
  id: "p" + i, name: NAMES[i], key_id: "k1", created_at: NOW - 30 * DAY, deleted_at: null, family: "gecko",
  layers: { common: layer(true), firefox: layer(true), waterfox: layer(false), zen: layer(false), chromium: layer(false), chrome: layer(false), brave: layer(false), vivaldi: layer(false), edge: layer(false) },
  ...extra,
});
const variant = (pid, extra = {}) => ({ profile_id: pid, family: "firefox", local_name: "default", last_push_at: NOW - 2 * MIN, last_apply_at: NOW - 2 * MIN, pending_remote: false, in_use: false, guard: null, conflicts: 0, reported_at: NOW - MIN, ...extra });
const device = (name, variants, extra = {}) => ({ id: "d-" + name, name, created_at: NOW - 30 * DAY, last_seen_at: NOW - MIN, last_sync_at: NOW - MIN, revoked_at: null, key_ids: ["k1"], has_wrapped_key: true, variants, ...extra });
/** A computer that has been away: everything it says is as old as its last visit. */
function goAway(d, days = 21) {
  const at = NOW - days * DAY - MIN;
  d.name = "old-" + d.name;
  Object.assign(d, { last_seen_at: at, last_sync_at: at });
  for (const v of d.variants) Object.assign(v, { last_push_at: at, last_apply_at: at, reported_at: at });
}
function account({ profiles = 0, computers = 1, deleted = 0, conflict = false, away = [], paused = false, used = 1000 } = {}) {
  const live = Array.from({ length: profiles }, (_, i) => profile(i));
  const gone = Array.from({ length: deleted }, (_, i) => profile(11 - i, { deleted_at: NOW - (i + 1) * DAY }));
  const devices = COMPUTERS.slice(0, computers).map((name, d) => device(name, live.map((p, i) => variant(p.id, { conflicts: conflict && i === 1 && d === 1 ? 2 : 0 }))));
  for (const d of away) goAway(devices[d]);
  return {
    now: NOW, profiles: [...live, ...gone], devices,
    account: { id: "a1", name: "Alice", primary_key_id: "k1", key_ids: ["k1"], sync_settings: { push_every_min: null, poll_every_min: null, paused }, usage: { storage_bytes_used: used, storage_bytes_limit: 1_000_000_000, storage_bytes_overridden: false, commits_today: 1, commits_per_day_limit: 500 } },
  };
}


const snapshot = (id, at, computer, l = "common") => ({ id, parent_id: null, merge_parent_id: null, device_id: "d-" + computer, device_name: computer, created_at: at, size: 1000, layer: l });
const HISTORY = {
  common: [snapshot("c".repeat(63) + "3", NOW - 2 * MIN, "laptop"), snapshot("c".repeat(63) + "2", NOW - DAY, "desktop")],
  firefox: [snapshot("f".repeat(63) + "1", NOW - 3 * DAY, "desktop", "firefox")],
};
const side = (title) => ({ present: true, text: title });
const conflict = (i, key, extra = {}) => ({ id: "c" + i, layer: "common", snapshot: "s", kind: "pref", key, kept: "local", at: NOW - MIN, current: side("https://example.org/a"), other: side("https://example.org/b"), current_from: { by: "desktop", when: NOW - 10 * MIN }, other_from: { by: "laptop", when: NOW - DAY }, can_swap: true, current_hash: "h" + i, ...extra });
const status = (extra = {}) => ({ mode: "local", version: "0.13.0", commit: "unknown", enrolled: true, unlocked: true, server: "https://foxsync.example.org", device_id: "d-desktop", device_name: "desktop", daemon_running: true, daemon_seen_at: NOW, linked: 2, policy: { version: 1, excluded: [], retention: { keep_all_days: 7, keep_daily_days: 30 } }, ...extra });

const browser = await chromium.launch({ executablePath: findChromium(), args: ["--no-sandbox"] });
const TYPES = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".woff2": "font/woff2", ".woff": "font/woff", ".svg": "image/svg+xml", ".png": "image/png" };
const errors = [];
/** world: {state, mode, status, groups, posts, startFails} */
async function open(world, hash = "#/", width = 1280) {
  const local = world.mode === "local";
  world.posts ??= [];
  const ctx = await browser.newContext({ viewport: { width, height: 900 } });
  await ctx.route(ORIGIN + "/**", async (route) => {
    const req = route.request();
    const url = new URL(req.url());
    const p = url.pathname.replace(/^\/(app\/)?/, "");
    const json = (body, code = 200) => route.fulfill({ status: code, contentType: "application/json", body: JSON.stringify(body) });
    const st = world.state;
    if (req.method() !== "GET") world.posts.push({ path: p, body: req.postData() ? JSON.parse(req.postData()) : null });
    const history = () => ({ snapshots: HISTORY[url.searchParams.get("layer")] ?? [], head: null, next_before: null });
    if (p === "ui-config.json") return json({ mode: local ? "local" : "remote", version: "0.13.0" });
    if (p === "api/session") return json({ email: "alice@example.org", account: { id: "a1", name: "Alice", primary_key_id: "k1", has_key: true, disabled: false }, is_admin: false, signup: null });
    if (p === "api/overview") return json(st);
    if (p === "api/settings" || p === "local-api/settings") {
      if (req.method() !== "GET") {
        Object.assign(st.account.sync_settings, JSON.parse(req.postData()));
        return json(local ? { job: "settings" } : st.account.sync_settings);
      }
      return json({ ...st.account.sync_settings, fetched_at: NOW });
    }
    if (/^api\/profiles\/[^/]+\/layers\/[^/]+\/snapshots/.test(p)) return json({ snapshots: HISTORY[p.split("/")[4]] ?? [], head: null, next_before: null });
    if (p === "api/deleted-profiles" || p === "local-api/deleted-profiles") return json({ profiles: [] });
    if (p === "api/keys/pending-verifiers") return json({ pending: [] });
    if (p === "local-api/exchange") return json({ token: "a".repeat(64) });
    if (p === "local-api/status") return json(world.status);
    if (p === "local-api/keys") return json({ held: ["k1"], account_keys: ["k1"], primary_key_id: "k1", has_key: true, added: [], needs: [] });
    if (p === "local-api/overview") return json({ remote: st, local: st.profiles.slice(0, 2).map((x) => ({ logical_id: x.id, family: "firefox", local_name: "default", path: "/home/alice/" + x.id, in_use: false, guard: null })), checked_at: NOW, last_sync_at: NOW - MIN, device_id: "d-desktop" });
    if (/^local-api\/profiles\/[^/]+\/history/.test(p)) return json(history());
    if (p === "local-api/conflicts") return json({ groups: world.groups ?? [] });
    if (p === "local-api/conflict-rules") return json({ rules: [] });
    if (p === "local-api/mappings") return json({ mappings: [] });
    if (p === "local-api/local-profiles") return json({ profiles: [] });
    if (p === "local-api/queue") return json({ items: [] });
    if (p === "local-api/log") return json({ lines: [] });
    if (p === "local-api/trash") return json([]);
    if (p === "local-api/setup") return json({ stage: "", onboard: { state: "idle" } });
    if (p === "local-api/update") return json({ current: "0.13.0", status: "up to date" });
    if (p === "local-api/service/enable") {
      if (world.startFails) return json({ error: { code: "service", message: "systemctl: Failed to connect to bus" } }, 500);
      world.status = status();
      return json({ ok: true });
    }
    if (p.startsWith("local-api/jobs/")) return json({ state: "done", progress: [], result: {} });
    if (p.startsWith("local-api/") && req.method() !== "GET") return json({ job: "j1" });
    if (p.startsWith("local-api/") || p.startsWith("api/")) return json({});
    const file = path.join(DIST, p || "index.html");
    if (file.startsWith(DIST) && fs.existsSync(file)) return route.fulfill({ contentType: TYPES[path.extname(file)] ?? "application/octet-stream", body: fs.readFileSync(file) });
    return route.fulfill({ status: 404, body: "" });
  });
  const page = await ctx.newPage();
  page.setDefaultTimeout(10_000);
  page.on("pageerror", (e) => errors.push(String(e)));
  if (local) {
    await page.goto(ORIGIN + "/#c=" + "b".repeat(32));
    await page.locator("h1").first().waitFor();
    await page.evaluate((h) => (location.hash = h), hash);
  } else await page.goto(ORIGIN + "/app/" + hash);
  await page.locator("h1").first().waitFor();
  return page;
}
const shot = (page, name) => pic(page, { path: path.join(SHOTS, name + ".png"), fullPage: true });
const sideways = (page) => page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth);
const body = (page) => page.locator("main").innerText();
const hold = async (page, locator) => {
  await locator.hover();
  await page.mouse.down();
  await page.waitForTimeout(3300);
  await page.mouse.up();
};
const must = (cond, say) => {
  if (!cond) throw new Error(say);
};

for (const width of [1280, 360]) {
  console.log(`##### ${width} px`);
  const two = () => account({ profiles: 2, computers: 2 });
  await step("overview: a change one computer has not fetched is not called in sync", async () => {
    const state = two();
    state.profiles[0].layers.common.last_commit_at = NOW - 10 * MIN;
    Object.assign(state.devices[0].variants[0], { last_push_at: NOW - 60 * MIN, last_apply_at: NOW - 60 * MIN });
    const p = await open({ state }, "#/", width);
    await p.locator("article.pcard").first().waitFor();
    await shot(p, `overview-waiting-${width}`);
    const t = await body(p);
    must(t.includes("Waiting for desktop") && !t.includes("Everything is in sync"), t);
    return !(await sideways(p));
  });
  await step("overview: no computers says so and links to connecting one", async () => {
    const state = account({ profiles: 2, computers: 0 });
    const p = await open({ state }, "#/", width);
    await p.getByTestId("no-computers").waitFor();
    await shot(p, `overview-no-computers-${width}`);
    must(!(await body(p)).includes("Everything is in sync"), "claims in sync");
    return !(await sideways(p));
  });
  await step("local overview: background sync not running is said, and Start it starts it", async () => {
    const world = { mode: "local", state: two(), status: status({ daemon_running: false, daemon_seen_at: NOW - 60 * MIN }) };
    const p = await open(world, "#/", width);
    await p.getByTestId("not-running").waitFor();
    await shot(p, `overview-not-running-${width}`);
    await p.getByTestId("start-background").focus();
    await p.keyboard.press("Enter");
    await p.getByTestId("not-running").waitFor({ state: "detached" });
    return world.posts.some((x) => x.path === "local-api/service/enable") && !(await sideways(p));
  });
  await step("local overview: a start that fails is said in words, the error behind Details", async () => {
    const world = { mode: "local", state: two(), startFails: true, status: status({ daemon_running: false, daemon_seen_at: 0 }) };
    const p = await open(world, "#/", width);
    await p.getByTestId("start-background").click();
    await p.getByText("foxsync could not start syncing in the background.").waitFor();
    await shot(p, `overview-start-failed-${width}`);
    must(!(await body(p)).includes("systemctl"), "the raw error is in sight");
    return !(await sideways(p));
  });
  await step("profile: earlier versions by day, ids only in Details, technical part closed; the website explains", async () => {
    const p = await open({ state: two() }, "#/profile/p0", width);
    await p.getByTestId("version").nth(2).waitFor();
    await shot(p, `profile-website-${width}`);
    const t = await body(p);
    must(t.includes("Yesterday") && !t.includes("cccccc") && !(await p.getByTestId("technical").getAttribute("open") !== null), t);
    await p.getByTestId("version").nth(1).getByTestId("bring-back").focus();
    await p.keyboard.press("Enter");
    await p.getByRole("dialog").getByText("Open foxsync on one of your computers", { exact: false }).waitFor();
    await shot(p, `profile-website-bring-back-${width}`);
    await p.keyboard.press("Escape");
    await p.getByRole("dialog").waitFor({ state: "detached" });
    return !(await sideways(p));
  });
  await step("local profile: bring back is held, takes the moment of the version and says what else goes back", async () => {
    const world = { mode: "local", state: two(), status: status() };
    const p = await open(world, "#/profile/p0", width);
    await p.getByTestId("version").nth(1).getByTestId("bring-back").click();
    const d = p.getByRole("dialog");
    await d.getByTestId("other-times").waitFor();
    const nameWidth = await p.locator(".mapped > span:not(.row)").nth(1).evaluate((e) => e.getBoundingClientRect().width);
    must(nameWidth > 60, `the linked profile's name is squeezed to ${nameWidth} px`);
    await shot(p, `profile-bring-back-${width}`);
    const button = d.getByRole("button", { name: "Bring it back" });
    await button.click();
    must(!world.posts.some((x) => x.path === "local-api/bring-back"), "one click was enough");
    await hold(p, button);
    await d.waitFor({ state: "detached" }).catch(async () => { throw new Error(await d.innerText()); });
    const sent = world.posts.find((x) => x.path === "local-api/bring-back");
    must(sent?.body.profile === "p0" && sent.body.at === NOW - DAY, JSON.stringify(sent));
    return !(await sideways(p));
  });
  await step("profile: delete is a held button, no name to type", async () => {
    const world = { state: two() };
    const p = await open(world, "#/profile/p0", width);
    await p.getByRole("button", { name: "Delete…" }).click();
    const d = p.getByRole("dialog");
    await d.getByRole("button", { name: "Delete profile" }).click();
    await shot(p, `profile-delete-${width}`);
    return (await d.locator("input").count()) === 0 && world.posts.length === 0 && !(await sideways(p));
  });
  await step("conflicts: who and when on both sides, the setting in words, a pick survives leaving the page", async () => {
    const world = { mode: "local", state: two(), status: status(), groups: [{ profile_id: "p0", name: "Work", conflicts: [conflict(1, "browser.startup.homepage"), conflict(2, "browser.search.defaultenginename")] }] };
    const p = await open(world, "#/conflicts", width);
    await p.getByTestId("keep-this").first().waitFor();
    const t = await body(p);
    must(/home page/i.test(t) && t.includes("desktop") && t.includes("laptop") && !t.includes("browser.startup.homepage"), t);
    await p.getByTestId("use-instead").first().focus();
    await p.keyboard.press("Enter");
    await shot(p, `conflicts-${width}`);
    // nothing lies over the Apply button (the menu at the bottom of a narrow window did)
    const covered = await p.getByTestId("apply-picks").evaluate((b) => {
      b.closest('[data-testid="apply-bar"]').scrollIntoView({ block: "end" });
      window.scrollTo(0, 0);
      const r = b.getBoundingClientRect();
      return !b.contains(document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2));
    });
    must(!covered, "the Apply button is covered");
    const picked = () => p.getByTestId("use-instead").first().getAttribute("aria-pressed");
    must((await picked()) === "true", "not picked");
    await p.evaluate(() => (location.hash = "#/"));
    await p.locator("article.pcard").first().waitFor();
    await p.evaluate(() => (location.hash = "#/conflicts"));
    await p.getByTestId("use-instead").first().waitFor();
    must((await picked()) === "true", "the pick was forgotten");
    return !(await sideways(p));
  });
  await step("the menu counts conflicts as the page does, not the computers that report them", async () => {
    const state = two();
    for (const d of state.devices) d.variants[0].conflicts = 3;
    const p = await open({ state }, "#/", width);
    await p.locator("article.pcard").first().waitFor();
    const link = await p.locator('a[href="#/conflicts"]').first().innerText();
    must(/\b3\b/.test(link), link);
  });
  for (const mode of ["remote", "local"]) {
    await step(`settings (${mode}): pause applies at once, plain words, the rest closed`, async () => {
      const world = { mode, state: two(), status: status() };
      const p = await open(world, "#/settings", width);
      await p.getByTestId("pause-all").waitFor();
      await shot(p, `settings-${mode}-${width}`);
      const t = await body(p);
      must(!/command:|HTTP \d|Cloudflare|device\b/i.test(t), t);
      must(mode === "local" || t.includes("These settings are for all your computers."), t);
      must((await p.getByTestId("about").getAttribute("open")) === null, "About is open");
      await p.getByTestId("pause-all").focus();
      await p.keyboard.press("Enter");
      await p.getByTestId("pause-state").getByText("Syncing is paused", { exact: false }).waitFor();
      await p.getByTestId("about").locator("summary").first().click();
      await shot(p, `settings-${mode}-about-${width}`);
      must((await body(p)).includes("Passwords, cookies, open tabs and form entries are never synced."), "no sentence");
      return !(await sideways(p));
    });
    await step(`account (${mode}): the recovery key first, the keys behind a closed line`, async () => {
      const world = { mode, state: two(), status: status() };
      const p = await open(world, "#/account", width);
      const keys = p.locator('section[aria-label="Encryption keys"]');
      await keys.waitFor();
      await shot(p, `account-${mode}-${width}`);
      must(!(await keys.locator("table").isVisible()), "the table is open");
      const t = await body(p);
      must(t.includes("Your account, how much it stores, and your recovery key.") && !t.includes("Syncs today") && !/command:/.test(t), t);
      must(mode === "local" || t.includes("open foxsync on a computer and go to Account"), t);
      await keys.locator("summary").click();
      await keys.locator("tbody tr").first().waitFor();
      return !(await sideways(p));
    });
  }
}
await step("no page error", async () => {
  must(!errors.length, errors.join("\n"));
});
await browser.close();
console.log(`== ${pass} passed, ${fail} failed`);
process.exit(fail ? 1 : 0);
