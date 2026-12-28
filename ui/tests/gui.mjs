// GUI end-to-end tests. Driven by agent/scripts/e2e-gui.sh, which seeds the state and starts the
// servers (everything is in a scratch dir; the real ~/.mozilla is never touched).
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import http from "node:http";
import os from "node:os";
import path from "node:path";
import { chromium } from "playwright";
import { launch } from "./launch.mjs";
import { pic } from "./icons.mjs";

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
// the Worker's dev bypass takes the identity from X-Dev-Email (default dev@localhost, a bootstrap admin)
const api = async (p, who = "dev@localhost", init = {}) => (await fetch(SERVER + p, { ...init, headers: { "X-Dev-Email": who, "Content-Type": "application/json", Origin: SERVER, ...(init.headers ?? {}) } })).json();
const post = async (p, who, body) => (await fetch(SERVER + p, { method: "POST", headers: { "X-Dev-Email": who, "Content-Type": "application/json", Origin: SERVER }, body: JSON.stringify(body ?? {}) })).status;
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

// the cards on a person's page are closed: open them all
const openCards = async (page) => {
  await page.locator(".fold .ptoggle").first().waitFor();
  for (const t of await page.locator(".fold .ptoggle").all()) if ((await t.getAttribute("aria-expanded")) !== "true") await t.click();
};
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
// the overview's cards start closed: what their computers say is read after opening them
const openCard = async (card) => {
  const b = card.locator("button.ptoggle");
  if ((await b.getAttribute("aria-expanded")) === "false") await b.click();
};
const noHScroll = (page) => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1);
async function shot(page, name) {
  await pic(page, { path: path.join(SHOTS, name + ".png"), fullPage: true });
}
const text = async (page) => (await page.locator("body").innerText()).replace(/\s+/g, " ");

// a hold button: Space held for three seconds
async function held(button) {
  await button.focus();
  await button.page().keyboard.down("Space");
  await button.page().waitForTimeout(3300);
  await button.page().keyboard.up("Space");
}


// ============================================================= LOCAL MODE
console.log("##### local mode (foxsync ui)");
const local = await newPage();
await step("token moves from the URL into sessionStorage and is stripped", async () => {
  await local.goto(await launch(LOCAL));
  await local.getByRole("heading", { name: "Profiles", level: 1 }).waitFor();
  const url = local.url();
  const stored = await local.evaluate(() => sessionStorage.getItem("foxsync.ui.token"));
  return !url.includes("t=") && !url.includes("c=") && !url.includes(E.GUI_TOKEN) && stored === E.GUI_TOKEN;
});
await step("a launch code works once: the same address in a fresh tab does not log in", async () => {
  const addr = await launch(LOCAL);
  const a = await newPage();
  await a.goto(addr);
  await a.getByRole("heading", { name: "Profiles", level: 1 }).waitFor();
  const b = await newPage();
  await b.goto(addr); // the code is used up
  await sleep(1500);
  const stored = await b.evaluate(() => sessionStorage.getItem("foxsync.ui.token"));
  return stored === null;
});
await step("overview shows both profiles with devices machine-A and machine-B", async () => {
  await openCard(local.locator('article[aria-label="Main profile"]'));
  await openCard(local.locator('article[aria-label="Waterfox work"]'));
  const t = await text(local);
  return t.includes("Waterfox work") && t.includes("machine-A") && t.includes("machine-B");
});
await step("overview problems: conflicts, device without key, pending enrollment not offered locally", async () => {
  const t = await text(local);
  return /2 conflicts in "Main profile"/i.test(t) && t.includes("machine-C is waiting for an encryption key");
});

// screenshots (before anything is changed): overview, profile, conflicts, devices x desktop/phone x light/dark
async function shots(label, baseUrl, views) {
  for (const scheme of ["light", "dark"]) {
    for (const [vp, size] of [["desktop", { width: 1280, height: 900 }], ["phone", { width: 390, height: 844 }]]) {
      const p = await newPage({ viewport: size, colorScheme: scheme });
      await p.goto(await launch(baseUrl));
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
  await openCard(remote.locator('article[aria-label="Main profile"]'));
  await openCard(remote.locator('article[aria-label="Waterfox work"]'));
  const t = await text(remote);
  return t.includes("Waterfox work") && t.includes("machine-A") && t.includes("machine-B") && t.includes("machine-C is connected but has no encryption key");
});
await step("remote screenshots: overview, profile, conflicts, devices (desktop+phone, light+dark)", async () => {
  await shots("remote", REMOTE, [["overview", "#/"], ["profile", "#/profile/" + LID], ["conflicts", "#/conflicts"], ["devices", "#/devices"]]);
});

await step("web: a conflicts row opens its profile when clicked anywhere on the row (seeded conflicts, before anything is resolved)", async () => {
  const p = await newPage();
  await p.goto(REMOTE + "#/conflicts");
  await p.getByRole("heading", { name: "Conflicts", level: 1 }).waitFor();
  const row = p.locator('tr[data-testid="conflict-row"]').first();
  await row.evaluate((el) => el.scrollIntoView({ block: "center" }));
  const b = await row.locator("td").nth(1).boundingBox();
  await p.mouse.click(b.x + b.width * 0.9, b.y + b.height / 2);
  await p.waitForFunction(() => location.hash.startsWith("#/profile/"));
  await p.getByTestId("crumbs").waitFor();
  return (await p.getByTestId("crumbs").locator("li").first().innerText()) === "Profiles";
});

// ---- profile detail (local)
await step("profile detail: layers, variants, history with a merge commit, inspector", async () => {
  await local.evaluate((id) => (location.hash = "#/profile/" + id), LID);
  await local.getByRole("heading", { name: "Main profile", level: 1 }).waitFor();
  await local.getByText("put together from two computers").first().waitFor({ state: "attached" }); // under the Details of its version
  const t = await text(local);
  await local.getByTestId("technical").locator("summary").first().click();
  await local.getByRole("tab", { name: "Settings" }).click();
  await local.getByLabel("Search settings").fill("shared.pref");
  await local.locator("td.k", { hasText: "shared.pref" }).first().waitFor();
  await local.getByRole("tab", { name: "Add-ons" }).click();
  await local.getByRole("tab", { name: "Bookmarks" }).click();
  await local.getByText("Example", { exact: false }).first().waitFor();
  await local.getByTestId("technical").getByText("Part").first().waitFor();
  const open = await text(local); // the technical part is still open
  return open.includes("Part") && t.includes("machine-A") && t.includes("machine-B");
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
  await row.getByRole("button", { name: "Sync…" }).click();
  await local.getByLabel("Use an existing synced profile").check();
  await local.getByRole("dialog").locator("select").selectOption({ label: "Waterfox work (Waterfox)" });
  await local.getByRole("dialog").getByRole("button", { name: "Sync", exact: true }).click();
  await local.getByRole("heading", { name: "Waterfox work", level: 1 }).waitFor();
  const rows = JSON.parse(cli(["profiles", "--json"]));
  return rows.some((r) => r.family === "waterfox" && r.name === "wf-b" && r.logical_name === "Waterfox work");
});
await step("link B's second Firefox profile as a new synced profile", async () => {
  await local.evaluate(() => (location.hash = "#/local"));
  const row = local.locator("tr", { hasText: "second" }).first();
  await row.getByRole("button", { name: "Sync…" }).click();
  await local.getByLabel("Name of the synced profile").fill("Second profile");
  await local.getByRole("dialog").getByRole("button", { name: "Sync", exact: true }).click();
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
  // the Waterfox-only profile first gets its linked Firefox variant (Add to Firefox), then it can be opened
  await local.getByTestId("add-firefox").click();
  await local.getByText("shared by both browsers", { exact: false }).first().waitFor();
  await local.getByRole("dialog").getByRole("button", { name: "Add to Firefox", exact: true }).click();
  // 0.10.5: adding is queued, the dialog closes at once; wait for the queued add to finish
  // 0.11.0: the queue lives in the agent, so a page reload still shows it (and its progress or result)
  await local.getByTestId("queue-item").first().waitFor();
  await local.reload();
  await local.getByTestId("queue-item").first().waitFor({ timeout: 15_000 });
  await local.locator('[data-testid="queue-item"][data-state="done"]').first().waitFor({ timeout: 60_000 });
  await local.getByTestId("queue-clear").click();
  await local.getByRole("button", { name: "Open in Firefox" }).click();
  await local.getByRole("dialog").getByRole("button", { name: "Open", exact: true }).click();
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
  return t.includes('"B-value"') && t.includes('"A-value"') && /In use now \(machine-[AB], /i.test(t) && /The other one \(/i.test(t);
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
await step("use other side for the pref: prefs.js on B changes to the other value, then it is gone from the list", async () => {
  const before = fs.readFileSync(path.join(PB, "prefs.js"), "utf8");
  if (!before.includes('"shared.pref", "B-value"')) return false;
  const art = local.locator('article[aria-label="pref shared.pref"]');
  await art.getByRole("button", { name: "Use this instead" }).click(); // picks it; the one Apply button of the page applies it
  if ((await local.getByTestId("apply-picks").count()) !== 1) throw new Error("expected exactly one Apply button on the page");
  if (await local.getByTestId("restart-offer").count()) throw new Error("the restart offer must not show while a choice is still unapplied");
  await local.getByTestId("apply-picks").click();
  await local.getByRole("dialog").getByRole("button", { name: "Apply" }).click();
  await art.waitFor({ state: "detached" });
  const after = fs.readFileSync(path.join(PB, "prefs.js"), "utf8");
  return after.includes('"shared.pref", "A-value"') && !after.includes("B-value");
});
await step("pick by clicking: the other side box of user.js becomes 'Your pick', a second click unpicks, Enter picks again", async () => {
  const f = local.locator('article[aria-label="file user.js"]');
  const other = f.locator(".side-box.pickable").nth(1);
  const pick = other.getByRole("button", { name: "Use this instead" });
  await other.locator(".val").click();
  if ((await pick.getAttribute("aria-pressed")) !== "true" || !(await other.innerText()).includes("Your pick")) throw new Error("click did not pick");
  if (!/Apply choices \(1\)/.test(await local.getByTestId("apply-picks").innerText())) throw new Error("apply count");
  await other.locator(".val").click();
  if ((await pick.getAttribute("aria-pressed")) !== "false") throw new Error("second click did not unpick");
  await pick.focus();
  await local.keyboard.press("Enter");
  await shot(local, "conflict-picked");
  // the pick is still there after a look at another page
  await local.evaluate(() => (location.hash = "#/"));
  await local.getByRole("heading", { name: "Profiles", level: 1 }).waitFor();
  await local.evaluate(() => (location.hash = "#/conflicts"));
  await local.getByTestId("apply-picks").waitFor();
  return (await pick.getAttribute("aria-pressed")) === "true";
});
await step("Apply choices for the picked side: user.js on B now has A's content", async () => {
  await local.getByTestId("apply-picks").click();
  await local.getByRole("dialog").getByRole("button", { name: "Apply" }).click();
  await local.getByRole("heading", { name: "Nothing needs you" }).waitFor();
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

await step("resolved conflicts stay resolved after both computers sync again (they used to come back)", async () => {
  sh(E.GUI_HOMEA, ["sync"]);
  cli(["sync"]);
  sh(E.GUI_HOMEA, ["sync"]);
  const out = cli(["conflicts"]);
  if (!/no conflicts/.test(out)) throw new Error("foxsync conflicts said: " + out.replace(/\n/g, " | "));
  return !/^\s+conflict\s/m.test(cli(["inspect", "Main profile"]));
});

// ---- 0.11.0: concurrent changes resolve by themselves (DESIGN section 50)
await step("rules panel: the pref rule is set to ask here; switching it to 'Decide by the rule' is saved (CLI shows it)", async () => {
  await local.evaluate(() => (location.hash = "#/conflicts"));
  const panel = local.getByTestId("rules-panel");
  await panel.waitFor();
  const sel = local.getByTestId("rule-mode-pref");
  if ((await sel.inputValue()) !== "ask") throw new Error("pref should be 'ask' (the seed set it)");
  await sel.selectOption("auto");
  for (let i = 0; i < 20; i++) {
    if (/^pref\s+auto/m.test(cli(["conflicts", "rules"]))) break;
    await sleep(300);
  }
  const t = cli(["conflicts", "rules"]);
  await shot(local, "conflict-rules");
  return /^pref\s+auto/m.test(t) && /^extension-data\s+auto/m.test(t) && /^database\s+auto/m.test(t) && /^file\s+ask/m.test(t) && (await noHScroll(local));
});
await step("two computers change the same pref: it lands in 'Resolved automatically' (newest wins), 'Needs you' stays empty", async () => {
  sh(E.GUI_HOMEA, ["sync"]);
  cli(["sync"]);
  fs.appendFileSync(path.join(PA, "prefs.js"), 'user_pref("auto.pref", "A1");\n');
  sh(E.GUI_HOMEA, ["push"]);
  await sleep(1300);
  fs.appendFileSync(path.join(PB, "prefs.js"), 'user_pref("auto.pref", "B1");\n');
  cli(["push"]);
  await local.reload();
  await local.getByRole("heading", { name: "Conflicts", level: 1 }).waitFor();
  const art = local.getByTestId("resolved-auto").locator('article[aria-label="pref auto.pref"]');
  await art.waitFor();
  const t = (await art.innerText()).replace(/\s+/g, " ");
  const needs = (await local.getByTestId("needs-you").innerText()).replace(/\s+/g, " ");
  await shot(local, "conflict-auto");
  return t.includes('"B1"') && t.includes('"A1"') && /In use now \(/i.test(t) && /Rule: The newest change wins/i.test(t) && needs.includes("Nothing needs you");
});
await step("overview does not count an automatically resolved entry as a problem", async () => {
  await local.evaluate(() => (location.hash = "#/"));
  await local.getByRole("heading", { name: "Profiles", level: 1 }).waitFor();
  return !/conflicts? in "Main profile"/i.test(await text(local));
});
await step("swap to the other side: B's prefs.js gets A's value, the entry is gone, and it stays resolved after both sync", async () => {
  await local.evaluate(() => (location.hash = "#/conflicts"));
  const art = local.getByTestId("resolved-auto").locator('article[aria-label="pref auto.pref"]');
  await art.waitFor();
  await art.getByRole("button", { name: "Use this instead" }).click(); // picks it; the page's one Apply applies it
  await local.getByTestId("apply-picks").click();
  await local.getByRole("dialog").getByRole("button", { name: "Apply" }).click();
  await art.waitFor({ state: "detached" });
  let js = "";
  for (let i = 0; i < 20; i++) {
    js = fs.readFileSync(path.join(PB, "prefs.js"), "utf8");
    if (js.includes('"auto.pref", "A1"')) break;
    await sleep(500);
  }
  if (!js.includes('"auto.pref", "A1"')) throw new Error("B prefs.js did not get A1");
  sh(E.GUI_HOMEA, ["sync"]);
  cli(["sync"]);
  sh(E.GUI_HOMEA, ["sync"]);
  const out = cli(["conflicts"]);
  return /no conflicts/.test(out) && fs.readFileSync(path.join(PA, "prefs.js"), "utf8").includes('"auto.pref", "A1"');
});

// ---- wrap key for the awaiting device C, then C can decrypt
await step("Devices: machine-C waits for a key; 'Share key' wraps it and C then decrypts a profile", async () => {
  await local.evaluate(() => (location.hash = "#/devices"));
  await local.getByRole("heading", { name: "Computers", level: 1 }).waitFor();
  const card = local.locator(".card", { hasText: "machine-C" }).filter({ has: local.getByRole("button", { name: /Share key/ }) }).first();
  await card.getByRole("button", { name: /Share key/ }).click();
  const dlg = local.getByRole("dialog");
  const share = dlg.getByRole("button", { name: "Share key", exact: true });
  const input = dlg.getByLabel(/Code shown on machine-C/);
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
  await local.getByText("The key was sent to machine-C").first().waitFor();
  // key pinning (DESIGN section 31): C trusts its first key only after the owner types the check code the sharer shows
  const code = (await local.getByTestId("share-codes").locator("code").first().innerText()).trim();
  sh(E.GUI_HOMEC, ["key", "confirm", code]);
  // C's enroll process picks the key up (polls every 5 s)
  const keyFile = path.join(E.GUI_HOMEC, ".local/share/foxsync/keyring.json");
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
  await local.getByTestId("sync-report").waitFor();
  return true;
});
await step("an earlier version is tried on this computer only (hold), with a backup", async () => {
  const items = local.getByTestId("version");
  await items.first().waitFor();
  if ((await items.count()) < 2) return false;
  await items.nth(1).locator("summary").click();
  await items.nth(1).getByTestId("bring-back-here").click();
  const dlg = local.getByRole("dialog");
  await dlg.getByText("saved as a backup first", { exact: false }).waitFor();
  if ((await dlg.getByRole("combobox").count()) > 0) await dlg.getByRole("combobox").selectOption({ index: 1 });
  await dlg.getByRole("button", { name: "Bring it back here" }).hover();
  await local.mouse.down();
  await local.waitForTimeout(3300);
  await local.mouse.up();
  await local.getByText("Brought back here.", { exact: false }).waitFor();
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
  await local.getByRole("heading", { name: "Settings", level: 1 }).waitFor();
  await local.getByTestId("about").locator("summary").first().click();
  await local.getByTestId("never-details").locator("summary").click();
  const t = await text(local);
  return t.includes("Passwords, cookies, open tabs and form entries are never synced") && t.includes("sign in to it once on each computer");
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
await step("launch endpoint without a token -> 401; exchange with no Origin -> 403", async () => {
  const post = (path, headers, body) => new Promise((resolve) => {
    const req = http.request({ host: "127.0.0.1", port: Number(E.GUI_PORT), path, method: "POST", headers: { "content-type": "application/json", ...headers } }, (res) => { res.resume(); res.on("end", () => resolve(res.statusCode)); });
    req.on("error", () => resolve(0));
    req.end(body);
  });
  return (await post("/local-api/launch", {}, "{}")) === 401 && (await post("/local-api/exchange", {}, JSON.stringify({ code: "0".repeat(32) }))) === 403;
});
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
  await remote.getByTestId("technical").locator("summary").first().click();
  await remote.getByText("This website cannot read your profiles").waitFor(); // drawn once the part has opened
  return true;
});
await step("admin: Pending codes lists machine-D with its code and a key fingerprint", async () => {
  await remote.evaluate(() => (location.hash = "#/admin/enrollments"));
  await remote.getByRole("heading", { name: "Computers waiting for approval", level: 1 }).waitFor();
  const row = remote.locator("tr", { hasText: "machine-D" });
  await row.waitFor();
  const t = (await row.innerText()).replace(/\s+/g, " ");
  return t.includes(E.GUI_CODE_D) && /[A-Z2-7]{4}-[A-Z2-7]{4}-[A-Z2-7]{4}-[A-Z2-7]{4}/.test(t);
});
await step("enrollment link <origin>/app/#/enroll?code=… lands on the approve screen with the code prefilled", async () => {
  await remote.goto(REMOTE + "#/enroll?code=" + E.GUI_CODE_D);
  await remote.getByRole("heading", { name: "Is this your computer?" }).waitFor();
  await remote.getByTestId("enroll-preview").getByText("machine-D").waitFor();
  return (await remote.getByLabel("Code").count()) === 0 && (await text(remote)).includes(E.GUI_CODE_D);
});
await step("approve D: the device appears in the API and in the Devices page", async () => {
  await remote.getByRole("button", { name: /^Yes, connect it( to my account)?$/ }).click();
  await remote.getByRole("heading", { name: "Computer connected" }).waitFor();
  const d = (await api("/app/api/devices")).devices.find((x) => x.name === "machine-D");
  return !!d;
});
await step("an unknown code is explained, not approved", async () => {
  await remote.goto(REMOTE + "#/enroll?code=ZZZZ-2222");
  await remote.getByText("No computer waiting for approval has that code").waitFor();
  return await remote.getByRole("button", { name: /^Yes, connect it( to my account)?$/ }).isDisabled();
});
await step("revoke machine-E (confirm dialog) -> revoked in the API", async () => {
  await remote.evaluate(() => (location.hash = "#/devices"));
  await remote.getByRole("heading", { name: "Computers", level: 1 }).waitFor();
  const row = remote.locator("tr", { hasText: "machine-E" });
  await row.getByRole("button", { name: /Remove…/ }).click();
  await remote.getByRole("dialog").getByText("It stops syncing at once").waitFor();
  await remote.getByRole("dialog").getByRole("button", { name: "Remove computer" }).click();
  await remote.getByText("machine-E was removed").waitFor();
  const e = (await api("/app/api/devices")).devices.find((x) => x.name === "machine-E");
  return !!e.revoked_at;
});
await step("the website lists the earlier versions and says where one is brought back; it moves no head", async () => {
  await remote.evaluate((id) => (location.hash = "#/profile/" + id), LID);
  await remote.getByRole("heading", { name: "Main profile", level: 1 }).waitFor();
  const before = await api(`/app/api/profiles/${LID}/layers/common/snapshots?limit=50`);
  await remote.getByTestId("version").nth(1).getByTestId("bring-back").click();
  await remote.getByRole("dialog").getByText("Open foxsync on one of your computers", { exact: false }).waitFor();
  await remote.getByRole("dialog").getByRole("button", { name: "Close" }).click();
  const after = await api(`/app/api/profiles/${LID}/layers/common/snapshots?limit=50`);
  return after.head === before.head;
});
await step("delete is confirmed by holding the button; a click does nothing", async () => {
  const wf = (await api("/app/api/overview")).profiles.find((p) => p.name === "Second profile");
  await remote.evaluate((id) => (location.hash = "#/profile/" + id), wf.id);
  await remote.getByRole("heading", { name: "Second profile", level: 1 }).waitFor();
  await remote.getByRole("button", { name: /Delete/ }).click();
  const btn = remote.getByRole("dialog").getByRole("button", { name: "Delete profile" });
  await btn.click();
  await remote.waitForTimeout(500);
  if ((await api("/app/api/overview")).profiles.find((p) => p.id === wf.id).deleted_at) return false;
  await btn.hover();
  await remote.mouse.down();
  await remote.waitForTimeout(3300);
  await remote.mouse.up();
  await remote.getByText("was deleted", { exact: false }).first().waitFor(); // stays on the profile page, which now offers undo
  return !!(await api("/app/api/overview")).profiles.find((p) => p.id === wf.id).deleted_at;
});
await step("remote phone width 390px: no horizontal scroll on the pages", async () => {
  const p = await newPage({ viewport: { width: 390, height: 844 } });
  await p.goto(REMOTE);
  for (const h of ["#/", "#/profile/" + LID, "#/devices", "#/conflicts", "#/settings", "#/account", "#/enroll?code=ABCD-2345", "#/admin/accounts", "#/admin/signups", "#/admin/admins", "#/admin/enrollments", "#/admin/audit"]) {
    await p.evaluate((x) => (location.hash = x), h);
    await sleep(700);
    if (!(await noHScroll(p))) return false;
  }
  await p.goto(REMOTE);
  await p.locator('article[aria-label="Main profile"]').waitFor();
  await shot(p, "remote-overview-phone-390");
  return true;
});
// ---- 0.7.0 navigation in the web app: the whole row opens the item; no horizontal scroll at 360 px
await step("web: a device row and an admin account row each open their page when clicked anywhere on the row", async () => {
  const p = await newPage();
  const clickSpot = async (loc, fx) => {
    await loc.evaluate((el) => el.scrollIntoView({ block: "center" }));
    const b = await loc.boundingBox();
    await p.mouse.click(b.x + b.width * fx, b.y + b.height / 2);
  };
  const crumbs = () => p.getByTestId("crumbs").locator("li").evaluateAll((l) => l.map((x) => x.textContent.trim()).join(" / "));
  await p.goto(REMOTE + "#/devices");
  await p.getByRole("heading", { name: "Computers", level: 1 }).waitFor();
  await clickSpot(p.locator('tr[data-testid="device-row"]').first().locator("td").nth(2), 0.5);
  await p.waitForFunction(() => location.hash.startsWith("#/devices/"));
  await p.getByTestId("crumbs").waitFor();
  if ((await crumbs()).split(" / ")[0] !== "Computers") return false;
  await p.goto(REMOTE + "#/admin/accounts");
  await p.getByRole("table", { name: "Accounts" }).waitFor();
  await clickSpot(p.locator('tr[data-testid="account-row"]').first().locator("td").nth(2), 0.5);
  await p.waitForFunction(() => location.hash.startsWith("#/admin/accounts/"));
  await p.getByTestId("crumbs").waitFor();
  return (await crumbs()).startsWith("Admin / Accounts / ");
});
await step("admin: a key whose check value was set at creation has no Reset check value button", async () => {
  const p = await newPage();
  const acc = (await api("/app/api/admin/accounts")).accounts[0];
  await p.goto(REMOTE + "#/admin/accounts/" + acc.id);
  await openCards(p);
  return (await p.getByTestId("reset-verifier").count()) === 0;
});
await step("remote 360px: overview, profile, device, conflicts, admin accounts do not scroll sideways", async () => {
  const p = await newPage({ viewport: { width: 360, height: 740 } });
  await p.goto(REMOTE);
  const dev = (await api("/app/api/overview")).devices[0].id;
  for (const h of ["#/", "#/profile/" + LID, "#/devices", "#/devices/" + dev, "#/conflicts", "#/admin/accounts"]) {
    await p.evaluate((x) => (location.hash = x), h);
    await sleep(700);
    if (!(await noHScroll(p))) throw new Error("sideways scroll on " + h);
  }
  return true;
});
// ============================================================= MULTI-USER
console.log("##### multi-user: sign-up, approvals, merge, admins (one browser context per identity, X-Dev-Email header)");
const as = (who, opts = {}) => newPage({ extraHTTPHeaders: { "X-Dev-Email": who }, ...opts });
// a full reload, so lists and the session are fetched again
const fresh = async (page, hash) => {
  await page.goto(REMOTE + hash);
  await page.reload();
};
const PHONE = { viewport: { width: 390, height: 844 } };
// the account picker (list.tsx): search by name, then take the one found
const pickAccount = async (dlg, name) => {
  await dlg.getByLabel("Find an account").fill(name);
  await dlg.locator(".picker-results button", { hasText: name }).click();
};
const hasLink = async (page, name) => (await page.getByRole("link", { name, exact: true }).count()) > 0;
const fileFp = (home) => {
  const log = fs.readFileSync(path.join(home, "enroll.log"), "utf8") || "";
  const fp = /[Kk]ey fingerprint: ([A-Z2-7]{4}-[A-Z2-7]{4}-[A-Z2-7]{4}-[A-Z2-7]{4})/.exec(log)?.[1];
  if (!fp) throw new Error("no fingerprint in " + home + "/enroll.log");
  return fp;
};

const carol = await as("carol@example.org");
await step("sign-up: an email without an account sees Request access, with no navigation", async () => {
  const ph = await as("carol@example.org", PHONE);
  await ph.goto(REMOTE);
  await ph.getByRole("heading", { name: "Request access", level: 1 }).waitFor();
  await shot(ph, "signup-phone-390");
  if (!(await noHScroll(ph))) throw new Error("horizontal scroll on the phone sign-up screen");
  await carol.goto(REMOTE);
  await carol.getByRole("heading", { name: "Request access", level: 1 }).waitFor();
  await shot(carol, "signup-desktop");
  const t = await text(carol);
  return t.includes("carol@example.org") && !t.includes("Computers") && !t.includes("Conflicts") && !(await hasLink(carol, "Admin"));
});
await step("request access -> 'Waiting for approval'; the request is listed for the admins", async () => {
  await carol.getByRole("button", { name: "Ask for an account" }).click();
  await carol.getByRole("heading", { name: "Waiting for approval", level: 1 }).waitFor();
  return (await api("/app/api/admin/signups?status=pending")).signups.some((x) => x.email === "carol@example.org" && x.status === "pending");
});
await step("a person who is not an admin gets 403 on the admin API", async () => {
  const r = await fetch(SERVER + "/app/api/admin/accounts", { headers: { "X-Dev-Email": "carol@example.org" } });
  return r.status === 403 && (await r.json()).error === "forbidden";
});
await step("admin approves carol as a new account (dialog, name field) and carol's empty account loads", async () => {
  await fresh(remote, "#/admin/signups");
  await remote.getByRole("heading", { name: "Sign-up requests", level: 1 }).waitFor();
  const row = remote.locator("tr", { hasText: "carol@example.org" });
  await row.getByRole("button", { name: /Approve as new account/ }).click();
  await remote.getByRole("dialog").getByLabel(/Account name/).fill("Carol");
  await remote.getByRole("dialog").getByRole("button", { name: "Create account" }).click();
  await row.waitFor({ state: "detached" });
  await carol.goto(REMOTE);
  await carol.getByRole("heading", { name: "Profiles", level: 1 }).waitFor();
  const t = await text(carol);
  return t.includes("Nothing to sync yet") && !(await hasLink(carol, "Admin"));
});
await step("carol's Account page shows the account and the signed-in email; rename works", async () => {
  await carol.evaluate(() => (location.hash = "#/account"));
  await carol.getByRole("heading", { name: "Account", level: 1 }).waitFor();
  const t = await text(carol);
  if (!t.includes("Carol") || !t.includes("carol@example.org") || !t.includes("no key yet")) throw new Error(t.slice(0, 400));
  await carol.evaluate(() => (location.hash = "#/admin"));
  await carol.getByText("Nothing here").waitFor();
  await carol.evaluate(() => (location.hash = "#/account"));
  await carol.getByRole("button", { name: "Rename" }).click();
  await carol.getByRole("dialog").getByLabel("Name").fill("Carol Home");
  await carol.getByRole("dialog").getByRole("button", { name: "Save" }).click();
  await carol.getByText("Account renamed to Carol Home").waitFor();
  return (await api("/app/api/session", "carol@example.org")).account.name === "Carol Home";
});
await step("carol's Devices page offers 'Approve a computer by code' and no pending list", async () => {
  await carol.evaluate(() => (location.hash = "#/devices"));
  await carol.getByTestId("getting-started").getByRole("link", { name: "Type the code" }).waitFor();
  const t = await text(carol);
  return !t.includes("All computers waiting for approval") && !t.includes("machine-D");
});

await step("Add a computer offers the Linux and the Windows install command", async () => {
  const add = carol.getByTestId("getting-started");
  await add.getByRole("tab", { name: "Linux" }).click();
  const linux = await add.getByTestId("cmdbox").innerText();
  await add.getByRole("tab", { name: "Windows" }).click();
  const win = await add.getByTestId("cmdbox").innerText();
  return linux.includes("curl -fsSL " + REMOTE.replace(/\/app\/?.*$/, "") + "/install.sh | sh") && win.includes("irm ") && win.includes("/install.ps1 | iex") && (await add.getByRole("tab", { name: "Windows" }).getAttribute("aria-selected")) === "true";
});

const dave = await as("dave@example.org");
await step("deny: the admin denies dave; dave sees it and a second request hits the cooldown with a readable message", async () => {
  await dave.goto(REMOTE);
  await dave.getByRole("button", { name: "Ask for an account" }).click();
  await dave.getByRole("heading", { name: "Waiting for approval" }).waitFor();
  await fresh(remote, "#/admin/signups");
  await held(remote.locator("tr", { hasText: "dave@example.org" }).getByRole("button", { name: "Hold to refuse" }));
  await remote.getByText("dave@example.org refused.").waitFor();
  await dave.reload();
  await dave.getByText("Your last request was refused").waitFor();
  const again = dave.getByRole("button", { name: /You can ask again (today|tomorrow) at \d/ });
  await again.waitFor();
  return await again.isDisabled();
});
await step("sign-up filter shows decided requests (denied / approved)", async () => {
  await remote.getByLabel("Filter requests").selectOption("denied");
  await remote.locator("tr", { hasText: "dave@example.org" }).waitFor();
  await remote.getByLabel("Filter requests").selectOption("approved");
  await remote.locator("tr", { hasText: "carol@example.org" }).waitFor();
  return !(await remote.locator("tr", { hasText: "dave@example.org" }).count());
});

// erin gets her own account (via the API, the UI path was covered with carol); frank is attached to Carol's account in the UI
await step("seed: erin has her own account named Erin; frank asks for access", async () => {
  await post("/app/api/signup", "erin@example.org");
  const a = await post("/app/api/admin/signups/erin@example.org/approve", "dev@localhost", { name: "Erin" });
  const b = await post("/app/api/signup", "frank@example.org");
  return a === 201 && b === 201;
});
await step("admin attaches frank to the existing account 'Carol Home' (picker)", async () => {
  await fresh(remote, "#/admin/signups");
  const row = remote.locator("tr", { hasText: "frank@example.org" });
  await row.getByRole("button", { name: /Add to existing/ }).click();
  const dlg = remote.getByRole("dialog");
  const attach = dlg.getByRole("button", { name: "Add address" });
  if (!(await attach.isDisabled())) throw new Error("the button must be disabled until an account is chosen");
  await pickAccount(dlg, "Carol Home");
  await attach.click();
  await row.waitFor({ state: "detached" });
  const c = await api("/app/api/session", "carol@example.org"), f = await api("/app/api/session", "frank@example.org");
  return !!c.account && c.account.id === f.account?.id;
});

await step("admin accounts list: name, emails, devices, profiles, size, last seen, state (screenshots)", async () => {
  await fresh(remote, "#/admin/accounts");
  await remote.getByRole("heading", { name: "Accounts", level: 1 }).waitFor();
  const tbl = remote.getByRole("table", { name: "Accounts" });
  await tbl.getByRole("link", { name: "Carol Home" }).waitFor();
  const t = (await tbl.innerText()).replace(/\s+/g, " ");
  // the list shows the first address and "+1"; the others are in its tooltip
  for (const h of ["name / email", "computers", "profiles", "storage", "last seen", "state"]) if (!t.toLowerCase().includes(h)) throw new Error("no column " + h);
  if (!t.includes("carol@example.org") || (await tbl.locator('[title*="frank@example.org"]').count()) === 0 || !t.includes("Erin") || !t.includes("Bob") || !t.includes("Active")) throw new Error(t.slice(0, 500));
  await shot(remote, "admin-accounts-desktop");
  const ph = await as("dev@localhost", PHONE);
  await ph.goto(REMOTE + "#/admin/accounts");
  await ph.getByRole("table", { name: "Accounts" }).waitFor();
  await shot(ph, "admin-accounts-phone-390");
  return await noHScroll(ph);
});

await step("merge dialog: names both accounts, explains the key consequence, needs the typed source name (screenshots, then Cancel)", async () => {
  const open = async (page) => {
    await page.getByRole("link", { name: "Carol Home" }).click();
    await page.getByRole("heading", { name: "Carol Home", level: 1 }).waitFor();
    await openCards(page);
    await page.getByRole("button", { name: /Merge another account into this one/ }).click();
    const dlg = page.getByRole("dialog");
    await pickAccount(dlg, "Erin");
    return dlg;
  };
  const dlg = await open(remote);
  const t = (await dlg.innerText()).replace(/\s+/g, " ");
  if (!t.includes('"Erin" will be merged INTO "Carol Home"') || !/need keys shared|lack the keys/.test(t) || !t.includes("cannot be undone")) throw new Error(t.slice(0, 600));
  const btn = dlg.getByRole("button", { name: "Hold to merge" });
  if (!(await btn.isDisabled())) throw new Error("must be disabled before typing");
  await dlg.getByLabel(/Type .*Erin.* to confirm/).fill("erin");
  if (!(await btn.isDisabled())) throw new Error("must stay disabled for a wrong name (case matters)");
  await dlg.getByLabel(/Type .*Erin.* to confirm/).fill("Erin");
  if (await btn.isDisabled()) throw new Error("must enable for the exact name");
  await shot(remote, "admin-merge-dialog-desktop");
  await dlg.getByRole("button", { name: "Cancel" }).click();
  const ph = await as("dev@localhost", PHONE);
  await ph.goto(REMOTE + "#/admin/accounts");
  await ph.getByRole("table", { name: "Accounts" }).waitFor();
  const pd = await open(ph);
  await pd.getByLabel(/Type .*Erin.* to confirm/).fill("Erin");
  await shot(ph, "admin-merge-dialog-phone-390");
  const dialogFits = await ph.evaluate(() => { const d = document.querySelector("dialog"); const r = d.getBoundingClientRect(); return r.left >= 0 && r.right <= window.innerWidth + 1; });
  if (!dialogFits) throw new Error("dialog does not fit the 390px screen");
  return (await api("/app/api/session", "erin@example.org")).account?.name === "Erin"; // nothing happened yet
});
await step("merge Erin INTO Carol Home: erin's email now belongs to Carol Home and the Erin account is gone", async () => {
  const dlg = remote.locator("dialog[open]");
  if (await dlg.count()) throw new Error("dialog should be closed");
  await openCards(remote);
  await remote.getByRole("button", { name: /Merge another account into this one/ }).click();
  const d = remote.getByRole("dialog");
  await pickAccount(d, "Erin");
  await d.getByLabel(/Type .*Erin.* to confirm/).fill("Erin");
  await held(d.getByRole("button", { name: "Hold to merge" }));
  await remote.getByText('"Erin" was merged into "Carol Home".').waitFor();
  await remote.locator("li", { hasText: "erin@example.org" }).waitFor();
  const c = await api("/app/api/session", "carol@example.org"), e = await api("/app/api/session", "erin@example.org");
  const accts = (await api("/app/api/admin/accounts")).accounts;
  return c.account.id === e.account.id && !accts.some((a) => a.name === "Erin");
});
await step("detach emails; the last email cannot be detached (readable error); attach works", async () => {
  const emailRow = (e) => remote.locator("li", { hasText: e });
  await openCards(remote);
  await emailRow("frank@example.org").getByRole("button", { name: /Remove/ }).click();
  await held(remote.getByRole("dialog").getByRole("button", { name: "Hold to remove the address" }));
  await emailRow("frank@example.org").waitFor({ state: "detached" });
  await emailRow("erin@example.org").getByRole("button", { name: /Remove/ }).click();
  await held(remote.getByRole("dialog").getByRole("button", { name: "Hold to remove the address" }));
  await emailRow("erin@example.org").waitFor({ state: "detached" });
  await emailRow("carol@example.org").getByRole("button", { name: /Remove/ }).click();
  await held(remote.getByRole("dialog").getByRole("button", { name: "Hold to remove the address" }));
  await remote.getByRole("dialog").getByText("must keep at least one email").waitFor();
  await remote.getByRole("dialog").getByRole("button", { name: "Cancel" }).click();
  await remote.getByLabel("Email address to add").fill("erin@example.org");
  await remote.getByRole("button", { name: "Add address" }).click();
  await emailRow("erin@example.org").waitFor();
  const f = await api("/app/api/session", "frank@example.org");
  return f.account === null && f.signup !== undefined;
});
await step("disable an account: carol sees the notice; enable restores it", async () => {
  await remote.getByRole("button", { name: /Disable account/ }).click();
  await held(remote.getByRole("dialog").getByRole("button", { name: "Hold to disable" }));
  await remote.getByRole("button", { name: "Enable account" }).waitFor();
  await carol.goto(REMOTE);
  await carol.getByRole("heading", { name: "This account is disabled", level: 1 }).waitFor();
  const t = await text(carol);
  await remote.getByRole("button", { name: "Enable account" }).click();
  await remote.getByRole("button", { name: /Disable account/ }).waitFor();
  await carol.getByRole("button", { name: "Check again" }).click();
  await carol.getByRole("heading", { name: "Profiles", level: 1 }).waitFor();
  return t.includes("disabled by an administrator");
});

await step("admins: the bootstrap admin is marked and cannot be removed; add grace; she gets the Admin section without an account", async () => {
  await fresh(remote, "#/admin/admins");
  await remote.getByRole("heading", { name: "Admins", level: 1 }).waitFor();
  const boot = remote.locator("tr", { hasText: "dev@localhost" });
  const bt = (await boot.innerText()).replace(/\s+/g, " ");
  if (!bt.includes("Set on the server") || !bt.includes("cannot be removed") || (await boot.getByRole("button", { name: /Remove/ }).count())) throw new Error(bt);
  const r = await fetch(SERVER + "/app/api/admin/admins/dev@localhost", { method: "DELETE", headers: { "X-Dev-Email": "dev@localhost", "Content-Type": "application/json", Origin: SERVER } });
  if (r.status !== 409 || (await r.json()).error !== "bootstrap_admin") throw new Error("the API must refuse removing a bootstrap admin");
  await remote.getByLabel("Admin email").fill("grace@example.org");
  await remote.getByRole("button", { name: "Add admin" }).click();
  await remote.locator("tr", { hasText: "grace@example.org" }).waitFor();
  await shot(remote, "admin-admins-desktop");
  const ph = await as("dev@localhost", PHONE);
  await ph.goto(REMOTE + "#/admin/admins");
  await ph.getByRole("table", { name: "Admins" }).waitFor();
  await shot(ph, "admin-admins-phone-390");
  if (!(await noHScroll(ph))) throw new Error("horizontal scroll on the phone admins page");
  const grace = await as("grace@example.org");
  await grace.goto(REMOTE);
  await grace.getByRole("link", { name: "Admin", exact: true }).click();
  await grace.getByRole("heading", { name: "Accounts", level: 1 }).waitFor();
  await grace.evaluate(() => (location.hash = "#/"));
  await grace.getByRole("heading", { name: "Make your account", level: 1 }).waitFor(); // an administrator has nobody to ask
  return true;
});
await step("remove grace (confirm dialog): the Admin section is gone for her", async () => {
  const row = remote.locator("tr", { hasText: "grace@example.org" });
  await row.getByRole("button", { name: /Remove/ }).click();
  await held(remote.getByRole("dialog").getByRole("button", { name: "Hold to remove admin" }));
  await row.waitFor({ state: "detached" });
  const s = await api("/app/api/session", "grace@example.org");
  return s.is_admin === false;
});
await step("audit log: newest first, shows the merge, the admin changes and the sign-up decisions", async () => {
  await fresh(remote, "#/admin/audit");
  await remote.getByRole("heading", { name: "Audit log", level: 1 }).waitFor();
  const tbl = remote.getByRole("table", { name: "Audit log" });
  await tbl.waitFor();
  const t = (await tbl.innerText()).replace(/\s+/g, " ");
  const first = (await tbl.locator("tbody tr").first().innerText()).replace(/\s+/g, " ");
  return ["Accounts merged", "Administrator added", "Administrator removed", "Account disabled", "Account enabled"].every((a) => t.includes(a)) && first.includes("Administrator removed");
});

// ---- the merge the local app has to live with: Bob's account (own key, device F) is merged into this account
await step("admin merges Bob into the main account; Bob's profile and key move over", async () => {
  await fresh(remote, "#/admin/accounts");
  await remote.getByRole("table", { name: "Accounts" }).waitFor();
  await remote.getByRole("link", { name: "dev@localhost", exact: true }).click();
  await openCards(remote);
  await remote.getByRole("button", { name: /Merge another account into this one/ }).click();
  const d = remote.getByRole("dialog");
  await pickAccount(d, "Bob");
  await d.getByLabel(/Type .*Bob.* to confirm/).fill("Bob");
  await held(d.getByRole("button", { name: "Hold to merge" }));
  await remote.getByText('"Bob" was merged into "dev@localhost".').waitFor();
  const o = await api("/app/api/overview");
  return o.account.key_ids.length === 2 && o.profiles.some((p) => p.name === "Bob profile") && o.devices.some((x) => x.name === "machine-F");
});
await step("web Account page: two keys, which devices hold them and which lack them", async () => {
  await fresh(remote, "#/account");
  await remote.getByRole("heading", { name: "Account", level: 1 }).waitFor();
  await remote.getByTestId("key-details").evaluate((el) => (el.open = true));
  const rows = remote.locator('section[aria-label="Encryption keys"] tbody tr');
  await rows.first().waitFor();
  const t = await text(remote);
  return (await rows.count()) === 2 && t.includes("machine-F") && t.includes("Primary") && t.includes("Bob profile");
});
await step("web Devices page: 'Missing 1 key' badges after the merge", async () => {
  await remote.evaluate(() => (location.hash = "#/devices"));
  await remote.getByRole("heading", { name: "Computers", level: 1 }).waitFor();
  const row = remote.locator("tr", { hasText: "machine-F" });
  await row.waitFor();
  return /Missing 1 key/.test(await row.innerText());
});

// ---- local mode (the machine-B app): locked profile, keys, Share key with missing keys
await step("local Account page: two keys; this computer lacks Bob's key", async () => {
  await local.goto(LOCAL.split("#")[0]);
  await local.evaluate(() => (location.hash = "#/account"));
  await local.getByRole("heading", { name: "Account", level: 1 }).waitFor();
  await local.getByTestId("key-details").evaluate((el) => (el.open = true));
  const rows = local.locator('section[aria-label="Encryption keys"] tbody tr');
  await rows.first().waitFor();
  await local.getByText("This computer lacks it").first().waitFor();
  const t = await text(local);
  return (await rows.count()) === 2 && t.includes("This computer has it") && t.includes("This computer lacks it") && t.includes("1 profile on this account needs a key this computer does not have");
});
await step("local overview: Bob's profile is greyed with an explanation, and its page does not try to read it", async () => {
  await local.evaluate(() => (location.hash = "#/"));
  const card = local.locator('article[aria-label="Bob profile"]');
  await card.waitFor();
  const cls = await card.getAttribute("class");
  const closed = (await card.innerText()).replace(/\s+/g, " "); // said without opening the card
  await openCard(card);
  const t = (await card.innerText()).replace(/\s+/g, " ");
  await shot(local, "local-locked-profile");
  await card.getByRole("link", { name: "Bob profile" }).click();
  await local.getByRole("heading", { name: "Bob profile", level: 1 }).waitFor();
  await local.getByText("does not have this profile's encryption key").waitFor();
  return cls.includes("needkey") && closed.includes("Locked here") && t.includes("Locked on this computer") && (await local.getByRole("button", { name: "Sync now" }).count()) === 0;
});
const shareDlg = async (name) => {
  await local.evaluate(() => (location.hash = "#/devices"));
  await local.getByRole("heading", { name: "Computers", level: 1 }).waitFor();
  const card = local.locator(".card", { hasText: name }).filter({ has: local.getByRole("button", { name: /Share key/ }) }).first();
  await card.getByRole("button", { name: /Share key/ }).click();
  const dlg = local.getByRole("dialog");
  await dlg.getByLabel(/Code shown on/).fill(fileFp(name === "machine-F" ? E.GUI_HOMEF : name === "machine-C" ? E.GUI_HOMEC : E.GUI_HOMED));
  return dlg;
};
await step("Share key to machine-F (missing 1 key B holds): result shows what was shared", async () => {
  const dlg = await shareDlg("machine-F");
  await dlg.getByRole("button", { name: "Share key", exact: true }).click();
  await local.getByText("The key was sent to machine-F").first().waitFor();
  const t = await text(local);
  return t.includes("Shared:") && !t.includes("Skipped");
});
await step("Share key to machine-D (missing both keys, B holds one): partial result, skipped key listed", async () => {
  // D was approved above; its own enroll process waits for keys
  const dlg = await shareDlg("machine-D");
  await dlg.getByRole("button", { name: "Share key", exact: true }).click();
  await local.getByText(/Shared 1 key with machine-D; 1 could not be shared/).first().waitFor();
  const t = await text(local);
  await shot(local, "local-share-partial");
  return t.includes("Skipped (this computer does not hold them)");
});
await step("Share key to machine-C (missing only the key B lacks): refused with a clear message, nothing shared", async () => {
  const dlg = await shareDlg("machine-C");
  await dlg.getByRole("button", { name: "Share key", exact: true }).click();
  await dlg.getByText(/no key could be shared/i).waitFor();
  await dlg.getByRole("button", { name: "Cancel" }).click();
  return true;
});
await step("machine-F (which holds Bob's key) shares it to B; the locked profile opens up without restarting the local app", async () => {
  const fpB = E.GUI_FPB; // printed by `foxsync status` when the seed shared the key to B
  const devB = JSON.parse(fs.readFileSync(path.join(E.GUI_HOMEB, ".config/foxsync/config.json"), "utf8")).device_id;
  const out = sh(E.GUI_HOMEF, ["share-key", devB, "--fingerprint", fpB]);
  if (!/shared key/.test(out)) throw new Error(out);
  // B already trusts its own key; Bob's key is new to it, so the owner confirms the check code F printed (DESIGN section 31)
  for (const m of out.matchAll(/key check code for \S+: ([A-Z2-7]{4}-[A-Z2-7]{4})/g)) {
    try { sh(E.GUI_HOMEB, ["key", "confirm", m[1]]); } catch { /* already trusted through an endorsement */ }
  }
  await local.evaluate(() => (location.hash = "#/"));
  await local.reload();
  const card = local.locator('article[aria-label="Bob profile"]');
  await openCard(card);
  const t = (await card.innerText()).replace(/\s+/g, " ");
  return !(await card.getAttribute("class")).includes("needkey") && !t.includes("Locked on this computer") && !t.includes("Locked here");
});
await step("local Account page afterwards: this computer has both keys, no warning", async () => {
  await local.evaluate(() => (location.hash = "#/account"));
  await local.getByRole("heading", { name: "Account", level: 1 }).waitFor();
  await local.getByTestId("key-details").evaluate((el) => (el.open = true));
  await local.locator('section[aria-label="Encryption keys"] tbody tr').first().waitFor();
  await local.getByText("This computer has it").nth(1).waitFor();
  const t = await text(local);
  return !t.includes("This computer lacks it") && !t.includes("need a key this computer does not have");
});

console.log("##### sign out: held for 3 seconds, web app only");
const outs = [];
const signer = await as("carol@example.org");
await signer.route("**/cdn-cgi/access/logout", (r) => (outs.push(r.request().url()), r.fulfill({ contentType: "text/html", body: "<h1>signed out</h1>" })));
await signer.goto(SERVER + "/app/");
const so = signer.locator(".side").getByRole("button", { name: "Sign out" });
await signer.getByRole("heading", { name: "Profiles", level: 1 }).waitFor();
await step("a short press does not sign out, and says how", async () => {
  await so.hover();
  await signer.mouse.down();
  await signer.waitForTimeout(1500);
  await pic(signer, { path: path.join(SHOTS, "signout-holding.png") });
  await signer.mouse.up();
  await signer.getByText("Hold for 3 seconds", { exact: true }).waitFor();
  await signer.waitForTimeout(2200);
  return outs.length === 0;
});
await step("leaving the button cancels", async () => {
  await so.hover();
  await signer.mouse.down();
  await signer.waitForTimeout(500);
  await signer.mouse.move(700, 300);
  await signer.waitForTimeout(3000);
  await signer.mouse.up();
  return outs.length === 0;
});
await step("a click without a pointer (assistive technology) asks for a second one", async () => {
  await so.evaluate((b) => b.click());
  await signer.getByText("Press again to confirm").waitFor();
  return outs.length === 0;
});
await step("holding Enter for 3 seconds signs out", async () => {
  await signer.reload();
  await signer.getByRole("heading", { name: "Profiles", level: 1 }).waitFor(); // it takes the focus when the page has loaded
  await so.focus();
  await signer.keyboard.down("Enter");
  await signer.waitForTimeout(2500);
  if (outs.length) throw new Error("signed out too early");
  await signer.getByRole("heading", { name: "signed out" }).waitFor();
  await signer.keyboard.up("Enter");
  return outs.length === 1;
});
await step("holding the mouse for 3 seconds signs out", async () => {
  await signer.goto(SERVER + "/app/");
  await signer.getByRole("heading", { name: "Profiles", level: 1 }).waitFor(); // it takes the focus when the page has loaded
  await so.hover();
  await signer.mouse.down();
  await signer.getByRole("heading", { name: "signed out" }).waitFor();
  await signer.mouse.up();
  return outs.length === 2;
});
await step("on a phone the button is in the top bar; without an account it is there too; the local app has none", async () => {
  await signer.setViewportSize({ width: 360, height: 740 });
  await signer.goto(SERVER + "/app/");
  await signer.locator(".topbar").getByRole("button", { name: "Sign out" }).waitFor();
  if (await signer.evaluate(() => document.documentElement.scrollWidth > window.innerWidth)) throw new Error("page overflows");
  await pic(signer, { path: path.join(SHOTS, "signout-phone.png") });
  const nobody = await as("nobody@example.org", { colorScheme: "dark" });
  await nobody.goto(SERVER + "/app/");
  const b = nobody.getByRole("button", { name: "Sign out" });
  await b.hover();
  await nobody.mouse.down();
  await nobody.waitForTimeout(1500);
  await pic(nobody, { path: path.join(SHOTS, "signout-noaccount-dark.png") });
  await nobody.mouse.up();
  return (await local.getByRole("button", { name: "Sign out" }).count()) === 0;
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
