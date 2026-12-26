// The Backup pages with 300 people and 900 profiles (agent/scripts/seed-backup.py), at 360, 768 and 1280 px.
// Driven by agent/scripts/e2e-backuppages.sh.
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { chromium } from "playwright";

const E = process.env;
const need = (k) => E[k] ?? (console.error("missing env " + k), process.exit(2));
const SERVER = need("BK_SERVER"), SHOTS = need("BK_SHOTS");
let pass = 0, fail = 0;
const ok = (m) => (pass++, console.log("  PASS: " + m));
const bad = (m, e) => (fail++, console.log("  FAIL: " + m + (e ? " -- " + String(e.message ?? e).split("\n").slice(0, 3).join(" | ") : "")));
async function step(name, fn) {
  try {
    const why = await fn();
    if (why) bad(name, why);
    else ok(name);
  } catch (e) {
    bad(name, e);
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
const errors = [];

async function session(width) {
  const ctx = await browser.newContext({ viewport: { width, height: 900 } });
  const page = await ctx.newPage();
  page.setDefaultTimeout(60_000);
  page.on("pageerror", (e) => errors.push(e.message));
  const open = async (hash) => {
    await page.goto(SERVER + "/app/#/admin/" + hash);
    await page.reload();
    await page.locator(".admin-page h1").first().waitFor();
    await page.waitForLoadState("networkidle");
    await page.waitForFunction(() => !document.querySelector(".admin-page .loading"));
  };
  const shot = async (name) => {
    await page.screenshot({ path: path.join(SHOTS, `${name}-${width}.png`) });
    const wide = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
    if (wide > 1) throw new Error(`${name}: scrolls sideways by ${wide} px`);
  };
  const hold = async (name) => {
    const b = page.getByRole("button", { name });
    await b.scrollIntoViewIfNeeded();
    await b.hover();
    await page.mouse.down();
    await page.waitForTimeout(3300);
    await page.mouse.up();
  };
  return { ctx, page, open, shot, hold };
}

const tiles = (page) => page.getByTestId("bk-profile");
let groupAddress = "";

{
  const { ctx, page, open, shot, hold } = await session(1280);
  await step("profiles: 50 closed tiles of 900, searched by address and by person", async () => {
    await open("backup/profiles");
    await page.getByText("50 of 900").waitFor();
    if ((await page.getByTestId("bk-details").count()) !== 0) return "a tile is open";
    await shot("profiles");
    await page.getByRole("button", { name: "Show 50 more" }).click();
    await page.getByText("100 of 900").waitFor();
    await page.getByLabel("Search profile, person or email").fill("charlotte.vanderbilt002@");
    await page.getByText("3 of 3").waitFor();
    await page.getByLabel("Search profile, person or email").fill("Oakes 003");
    await page.getByText("3 of 3").waitFor();
    await page.getByLabel("Search profile, person or email").fill("no such thing");
    await page.getByText("No profile matches").waitFor();
  });
  await step("profiles: one tile opens at a time, by keyboard", async () => {
    await open("backup/profiles");
    await tiles(page).nth(0).locator(".bk-open").focus();
    await page.keyboard.press("Enter");
    await page.getByTestId("bk-details").getByText("Keeps the newest 10 versions").waitFor();
    await tiles(page).nth(1).locator(".bk-open").click();
    await page.getByTestId("bk-details").getByText("Keeps the newest").waitFor();
    if ((await page.getByTestId("bk-details").count()) !== 1) return "two tiles are open";
    await shot("profile-open");
  });
  await step("groups: empty, then a new group", async () => {
    await open("backup/groups");
    await page.getByText("No groups yet").waitFor();
    await shot("groups-empty");
    await page.getByRole("link", { name: "New group" }).click();
    await page.getByLabel("Name of the group").fill("Shop counter and everybody who helps out there at the weekends");
    await shot("group-new");
    await page.getByRole("button", { name: "Make the group" }).click();
    await page.getByRole("heading", { name: "Accounts in this group" }).waitFor();
    groupAddress = (await page.evaluate(() => location.hash)).replace("#/admin/", "");
  });
  await step("groups: accounts are searched and put in together", async () => {
    await page.getByRole("button", { name: "Add accounts…" }).click();
    const dlg = page.getByRole("dialog");
    await dlg.getByLabel("Search name or email").fill("Alice");
    await dlg.getByRole("button", { name: "Select all 30 matches" }).click();
    await dlg.getByText("This deletes nothing.").waitFor();
    await shot("group-add");
    await dlg.getByRole("button", { name: "Add 30" }).click();
    await page.getByText("30 accounts, 0 profiles").waitFor();
  });
  await step("groups: a tighter rule names what goes, needs the button held, and can be cancelled", async () => {
    for (const k of ["keep_hourly", "keep_daily", "keep_weekly", "keep_monthly", "keep_yearly"]) await page.getByTestId("group-" + k).fill("0");
    await page.getByTestId("group-keep_last").fill("2");
    const impact = page.getByTestId("group-review-impact");
    await impact.getByText(/This deletes \d+ old versions of \d+ profiles, .*not before tomorrow/).waitFor();
    await impact.scrollIntoViewIfNeeded();
    await shot("group-impact");
    await hold("Hold to save the group");
    await page.getByTestId("pending-change").waitFor();
    await page.evaluate(() => window.scrollTo(0, 0));
    await shot("group-pending");
    await page.getByRole("button", { name: "Cancel this change" }).click();
    await page.getByTestId("pending-change").waitFor({ state: "detached" });
    await page.waitForFunction(() => document.querySelector('[data-testid="group-keep_last"]')?.value === "10");
  });
  await step("profiles: two ticked profiles go into the group at once, and the filter finds them", async () => {
    await open("backup/profiles");
    await tiles(page).nth(0).getByRole("checkbox").check();
    await tiles(page).nth(1).getByRole("checkbox").check();
    await page.getByLabel("Group to put them in").selectOption({ index: 1 });
    await page.getByRole("button", { name: "Put into the group…" }).click();
    await page.getByRole("dialog").getByRole("button", { name: "Put them in" }).click();
    await page.getByRole("dialog").waitFor({ state: "detached" });
    await page.getByLabel("Group", { exact: true }).selectOption({ index: 1 });
    await page.waitForFunction(() => location.hash.includes("group="));
    await page.waitForLoadState("networkidle");
    await page.getByText(/^\d+ of \d+$/).waitFor();
    await shot("profiles-group");
  });
  await step("default settings: no list of accounts, a tighter rule is counted over all of them", async () => {
    await open("backup/default");
    await shot("default");
    for (const k of ["keep_hourly", "keep_daily", "keep_weekly", "keep_monthly", "keep_yearly"]) await page.getByTestId("ret-def-" + k).fill("0");
    await page.getByTestId("ret-def-keep_last").fill("5");
    await page.getByText(/This deletes \d+ old versions of \d+ profiles/).waitFor();
    await page.getByTestId("ret-review").scrollIntoViewIfNeeded();
    await shot("default-impact");
  });
  await ctx.close();
}

for (const width of [360, 768]) {
  const { ctx, page, open, shot } = await session(width);
  await step(`${width}px: profiles, an open tile, groups, a group, the add dialog, default`, async () => {
    await open("backup/profiles");
    await shot("profiles");
    await tiles(page).nth(0).locator(".bk-open").click();
    await page.getByTestId("bk-details").getByText("Keeps").waitFor();
    await tiles(page).nth(0).scrollIntoViewIfNeeded();
    await shot("profile-open");
    await open("backup/groups");
    await shot("groups");
    await open(groupAddress);
    await page.getByRole("heading", { name: "Accounts in this group" }).waitFor();
    await shot("group");
    await page.getByRole("heading", { name: "Accounts in this group" }).scrollIntoViewIfNeeded();
    await shot("group-members");
    await page.getByRole("button", { name: "Add profiles…" }).click();
    await page.getByRole("dialog").getByRole("checkbox").first().check();
    await page.getByRole("dialog").getByRole("button", { name: "Add 1" }).waitFor();
    await shot("group-add");
    await open("backup/default");
    await shot("default");
  });
  await ctx.close();
}

await step("no page errors", async () => errors.join(" | "));
await browser.close();
console.log(`== ${pass} passed, ${fail} failed`);
process.exit(fail ? 1 : 0);
