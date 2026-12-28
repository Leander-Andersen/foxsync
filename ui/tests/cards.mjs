// Overview profile cards (DESIGN section 91): the website's built page in headless Chromium, its API answered by this
// script, so that twelve profiles on five computers each need no computers. Driven by agent/scripts/e2e-cards.sh.
//   CARDS_SHOTS=<dir> node tests/cards.mjs      (needs a built ui/dist)
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import { pic } from "./icons.mjs";

const DIST = fileURLToPath(new URL("../dist/", import.meta.url));
const SHOTS = process.env.CARDS_SHOTS ?? (console.error("missing env CARDS_SHOTS"), process.exit(2));
fs.mkdirSync(SHOTS, { recursive: true });
const ORIGIN = "http://cards.test";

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
const layer = (on) => (on ? { head: "a".repeat(64), last_commit_at: NOW - 2 * MIN, last_commit_device: "laptop", size: 1000, commits: 41 } : { head: null, last_commit_at: null, size: null, commits: 0 });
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

const browser = await chromium.launch({ executablePath: findChromium(), args: ["--no-sandbox"] });
const TYPES = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".woff2": "font/woff2", ".woff": "font/woff", ".svg": "image/svg+xml", ".png": "image/png" };
const errors = [];
async function open(state, { width = 1280, init } = {}) {
  const ctx = await browser.newContext({ viewport: { width, height: 900 } });
  if (init) await ctx.addInitScript(init);
  await ctx.route(ORIGIN + "/**", async (route) => {
    const p = new URL(route.request().url()).pathname.replace(/^\/app\//, "");
    const json = (body) => route.fulfill({ contentType: "application/json", body: JSON.stringify(body) });
    if (p === "ui-config.json") return json({ mode: "remote", version: "0.13.0" });
    if (p === "api/session") return json({ email: "alice@example.org", account: { id: "a1", name: "Alice", primary_key_id: "k1", has_key: true, disabled: false }, is_admin: false, signup: null });
    if (p === "api/overview") return json(state);
    if (p === "api/deleted-profiles") return json({ profiles: state.profiles.filter((x) => x.deleted_at).map((x) => ({ id: x.id, name: x.name, deleted_at: x.deleted_at, remove_at: x.deleted_at + 30 * DAY })) });
    const file = path.join(DIST, p || "index.html");
    if (file.startsWith(DIST) && fs.existsSync(file)) return route.fulfill({ contentType: TYPES[path.extname(file)] ?? "application/octet-stream", body: fs.readFileSync(file) });
    return route.fulfill({ status: 404, body: "" });
  });
  const page = await ctx.newPage();
  page.setDefaultTimeout(15_000);
  page.on("pageerror", (e) => errors.push(String(e)));
  await page.goto(ORIGIN + "/app/");
  await page.getByRole("heading", { name: "Profiles", level: 1 }).waitFor();
  return page;
}
const shot = (page, name) => pic(page, { path: path.join(SHOTS, name + ".png"), fullPage: true });
const card = (page, name) => page.locator(`article[aria-label="${name}"]`);
const toggle = (page, name) => card(page, name).locator("button.ptoggle");
const openCards = (page) => page.locator("button.ptoggle[aria-expanded=true]").count();
const visibleRows = (page) => page.locator(".vrow:visible").count();
const sideways = (page) => page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth);
// words that do not fit their box (a clipped or ellipsed text)
const cut = (page) =>
  page.evaluate(() => [...document.querySelectorAll(".pcard *, .deleted *")].filter((e) => !e.classList.contains("sr") /* read out, never seen */ && e.clientWidth > 0 && e.scrollWidth > e.clientWidth + 1 && getComputedStyle(e).overflowX !== "visible").map((e) => e.className));

for (const width of [1280, 360]) {
  console.log(`##### ${width} px`);
  await step("no profile: the first steps, nothing to open", async () => {
    const p = await open(account(), { width });
    await p.locator(".gs-step").first().waitFor();
    await shot(p, `no-profile-${width}`);
    return (await p.getByTestId("toggle-all").count()) === 0 && !(await sideways(p));
  });
  await step("one profile: closed, no Open all, no search", async () => {
    const p = await open(account({ profiles: 1 }), { width });
    await card(p, "Work").waitFor();
    await shot(p, `one-profile-${width}`);
    return (await openCards(p)) === 0 && (await visibleRows(p)) === 0 && (await p.getByTestId("toggle-all").count()) === 0 && !(await sideways(p));
  });
  await step("12 profiles on 5 computers: closed, problems in words, nothing cut, no sideways scrolling", async () => {
    const p = await open(account({ profiles: 12, computers: 5, conflict: true, away: [2] }), { width });
    await card(p, "Work").waitFor();
    await shot(p, `twelve-${width}`);
    const line = await card(p, "Private").innerText();
    if (!line.includes("Conflict on 1 computer") || !line.includes("1 computer away for 21 days") || line.includes("Up to date")) throw new Error(line);
    if (!/5 computers/.test(line)) throw new Error(line);
    const c = await cut(p);
    if (c.length) throw new Error("cut: " + c);
    const b = await toggle(p, "Work").boundingBox();
    if (b.width < 44 || b.height < 44) throw new Error("arrow " + b.width + "x" + b.height);
    return (await visibleRows(p)) === 0 && !(await sideways(p));
  });
  await step("a conflict is visible while closed, and the open card says which computer", async () => {
    const p = await open(account({ profiles: 2, computers: 3, conflict: true }), { width });
    await card(p, "Private").getByText("Conflict on 1 computer").waitFor();
    await shot(p, `conflict-closed-${width}`);
    await toggle(p, "Private").click();
    await card(p, "Private").getByText("2 conflicts to review").waitFor();
    await shot(p, `conflict-open-${width}`);
    return !(await sideways(p)) && (await cut(p)).length === 0;
  });
  await step("one computer away: still in sync, said in muted words, not counted as a problem", async () => {
    const p = await open(account({ profiles: 4, computers: 3, away: [2] }), { width });
    const c = card(p, "Work");
    const t = await c.innerText();
    if (!t.includes("Up to date") || !t.includes("1 computer away for 21 days") || (await c.locator(".pflag").count())) throw new Error(t);
    await shot(p, `away-only-${width}`);
    await toggle(p, "Work").click();
    await c.getByText("Not seen for 21 days").waitFor();
    await shot(p, `away-only-open-${width}`);
    await p.getByRole("checkbox", { name: "Only those needing attention" }).check();
    return (await p.locator("article.pcard").count()) === 0 && !(await sideways(p));
  });
  await step("away plus a conflict: the conflict is the warning, the away line is below it", async () => {
    const p = await open(account({ profiles: 4, computers: 4, conflict: true, away: [2, 3] }), { width });
    const c = card(p, "Private");
    await c.getByText("2 computers away").waitFor();
    await shot(p, `away-conflict-${width}`);
    const flag = await c.locator(".pflag").boundingBox(), note = await c.locator(".paway").boundingBox();
    if ((await c.locator(".pflag").count()) !== 1 || note.y < flag.y + flag.height - 1) throw new Error("not below");
    await p.getByRole("checkbox", { name: "Only those needing attention" }).check();
    return (await p.locator("article.pcard").count()) === 1 && !(await sideways(p)) && (await cut(p)).length === 0;
  });
  await step("every computer away: a warning", async () => {
    const p = await open(account({ profiles: 2, computers: 2, away: [0, 1] }), { width });
    await card(p, "Work").locator(".pflag.warn", { hasText: "No computer seen for 21 days" }).waitFor();
    await shot(p, `all-away-${width}`);
    const t = await card(p, "Work").innerText();
    return !t.includes("Up to date") && (await card(p, "Work").locator(".paway").count()) === 0 && !(await sideways(p));
  });
  if (width === 360)
    await step("360 px: a state under the name starts where the name does", async () => {
      const p = await open(account({ profiles: 2, computers: 3, away: [2] }), { width });
      const n = await card(p, "Work").locator("h3").boundingBox(), st = await card(p, "Work").locator(".pstatus").boundingBox();
      return st.y > n.y + n.height - 1 && Math.abs(st.x - n.x) < 2;
    });
  await step("a deleted profile: behind a closed line that opens", async () => {
    const p = await open(account({ profiles: 2, computers: 2, deleted: 1 }), { width });
    const box = p.getByTestId("deleted-profiles");
    await box.getByText("1 deleted profile").waitFor();
    if (await p.getByTestId("deleted-row").isVisible()) throw new Error("open by itself");
    await shot(p, `deleted-closed-${width}`);
    await p.getByTestId("deleted-summary").focus();
    await p.keyboard.press("Enter");
    await box.getByRole("button", { name: "Undo delete" }).waitFor();
    await shot(p, `deleted-open-${width}`);
    return !(await sideways(p));
  });
  await step("only deleted profiles: the list is open", async () => {
    const p = await open(account({ deleted: 1 }), { width });
    await p.getByRole("button", { name: "Undo delete" }).waitFor();
    await shot(p, `deleted-only-${width}`);
    return !(await sideways(p));
  });
}

console.log("##### opening and closing");
const state = account({ profiles: 12, computers: 5 });
const p = await open(state);
await card(p, "Work").waitFor();
await step("keyboard: Enter on the arrow opens, Space closes", async () => {
  const b = toggle(p, "Work");
  const body = await b.getAttribute("aria-controls");
  await b.focus();
  await p.keyboard.press("Enter");
  if ((await b.getAttribute("aria-expanded")) !== "true" || !(await p.locator("#" + body).isVisible())) return false;
  await p.keyboard.press("Space");
  return (await b.getAttribute("aria-expanded")) === "false" && !(await p.locator("#" + body).isVisible());
});
await step("keyboard: Tab goes from the arrow to the profile's name, which opens the profile page", async () => {
  await toggle(p, "Work").focus();
  await p.keyboard.press("Tab");
  if ((await p.evaluate(() => document.activeElement.textContent)) !== "Work") return false;
  await p.keyboard.press("Enter");
  await p.getByTestId("crumbs").waitFor();
  await p.goBack();
  await card(p, "Work").waitFor();
  return (await openCards(p)) === 0;
});
await step("a click on free space in the line opens the card; it has Open profile; a reload remembers it", async () => {
  const b = await card(p, "School").locator(".pmeta").boundingBox();
  await p.mouse.click(b.x + 5, b.y + b.height / 2);
  await card(p, "School").getByRole("link", { name: "Open profile" }).waitFor();
  await p.reload();
  await card(p, "School").getByRole("link", { name: "Open profile" }).waitFor();
  return (await openCards(p)) === 1;
});
await step("Open all, then Close all", async () => {
  await p.getByTestId("toggle-all").click();
  const all = await openCards(p);
  await shot(p, "all-open-1280");
  if (all !== 12 || (await p.getByTestId("toggle-all").innerText()) !== "Close all") return false;
  await p.getByTestId("toggle-all").click();
  return (await openCards(p)) === 0;
});
await step("search finds a computer's name", async () => {
  state.devices[0].variants = state.devices[0].variants.filter((v) => v.profile_id === "p3");
  state.devices[0].name = "attic";
  await p.reload();
  await card(p, "Work").waitFor();
  await p.getByRole("searchbox").fill("attic");
  return (await p.locator("article.pcard").count()) === 1 && (await card(p, "Shop").count()) === 1;
});
await step("ids of profiles that are gone are dropped from what is remembered", async () => {
  await p.evaluate(() => localStorage.setItem("foxsync.cards", JSON.stringify({ gone: 1, p1: 1 })));
  await p.reload();
  await toggle(p, "Work").click();
  const kept = await p.evaluate(() => Object.keys(JSON.parse(localStorage.getItem("foxsync.cards"))).sort().join());
  return kept === "p0,p1";
});
await step("with storage blocked the cards start closed and still open", async () => {
  const q = await open(account({ profiles: 2 }), { init: () => Object.defineProperty(window, "localStorage", { get: () => { throw new Error("blocked"); } }) });
  await toggle(q, "Work").click();
  return (await openCards(q)) === 1;
});
await step("a paused account is not called in sync", async () => {
  const q = await open(account({ profiles: 2, paused: true }), { width: 360 });
  await card(q, "Work").getByText("Paused", { exact: true }).waitFor();
  await shot(q, "paused-360");
  return !(await card(q, "Work").innerText()).includes("Up to date");
});
await step("full storage is said above the closed cards, with a way to the usage", async () => {
  const q = await open(account({ profiles: 2, used: 1_000_000_000 }), { width: 360 });
  const t = await q.getByTestId("storage-full").innerText();
  await shot(q, "storage-full-360");
  return t.includes("Storage is full") && t.includes("Delete profiles you no longer need") && (await q.getByTestId("storage-full").getByRole("link", { name: "See usage" }).count()) === 1 && !(await sideways(q));
});
await step("no errors on any of the pages", async () => errors.length === 0 || (console.log(errors), false));

await browser.close();
console.log(`== ${pass} passed, ${fail} failed`);
process.exit(fail ? 1 : 0);
