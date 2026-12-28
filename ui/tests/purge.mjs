// The pages of DESIGN section 93 on the real website against a local Worker. Driven by agent/scripts/e2e-startover.sh:
// PG_PHASE = deletenow | held | accept | silent | startover | keystep | pause.
// keystep opens the local app (PG_LOCAL: its session address) and expects a new recovery key, another than PG_OLD_KEY. PG_SILENT: computers that cannot say. PG_HELD: computers the page must name as having the key;
// PG_REMOVED: removed computers it must list; PG_TICK: computers to tick. All comma separated.
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { chromium } from "playwright";
import { launch } from "./launch.mjs";
import { pic } from "./icons.mjs";

const need = (k) => process.env[k] ?? (console.error("missing env " + k), process.exit(2));
const list = (k) => (process.env[k] ?? "").split(",").filter(Boolean);
const SERVER = need("PG_SERVER"), PHASE = need("PG_PHASE"), SHOTS = need("PG_SHOTS"), TAG = process.env.PG_TAG ?? PHASE;

let fail = 0;
const ok = (m) => console.log("  PASS: " + m);
const bad = (m, e) => (fail++, console.log("  FAIL: " + m + (e ? " -- " + String(e.message ?? e).split("\n").slice(0, 4).join(" | ") : "")));
function findChromium() {
  if (process.env.PLAYWRIGHT_CHROMIUM) return process.env.PLAYWRIGHT_CHROMIUM;
  const base = path.join(os.homedir(), ".cache", "ms-playwright");
  const dirs = fs.readdirSync(base).filter((d) => /^chromium_headless_shell-\d+$/.test(d)).sort((a, b) => parseInt(b.split("-")[1]) - parseInt(a.split("-")[1]));
  return path.join(base, dirs[0], "chrome-headless-shell-linux64", "chrome-headless-shell");
}
const browser = await chromium.launch({ executablePath: findChromium(), args: ["--no-sandbox"] });
const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
page.setDefaultTimeout(30_000);
const errors = [];
page.on("pageerror", (e) => errors.push(e.message));
page.on("console", (m) => m.type() === "error" && errors.push(m.text()));

async function hold(button, ms) {
  await button.scrollIntoViewIfNeeded();
  await button.hover();
  await page.mouse.down();
  await page.waitForTimeout(ms);
  await page.mouse.up();
}
async function step(name, fn) {
  try {
    if ((await fn()) === false) bad(name);
    else ok(name);
  } catch (e) {
    bad(name, e);
    await page.screenshot({ path: path.join(SHOTS, `fail-${TAG}.png`), fullPage: true }).catch(() => {});
  }
}
/** Desktop and phone width; on the phone nothing may be wider than the screen. */
async function shot(n) {
  await pic(page, { path: path.join(SHOTS, n + ".png"), fullPage: true });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.waitForTimeout(300);
  await pic(page, { path: path.join(SHOTS, n + "-phone.png"), fullPage: true });
  await step(`${n}: fits a phone`, async () => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth));
  await page.setViewportSize({ width: 1280, height: 900 });
}
const section = page.getByTestId("new-key");
const open = async () => {
  await page.goto(SERVER + "/app/#/account");
  await page.getByText("Lost your recovery key?").click();
};
const button = page.getByRole("button", { name: "Delete and start over" });

if (PHASE === "deletenow") {
  await page.goto(SERVER + "/app/#/");
  const row = page.getByTestId("deleted-row").filter({ hasText: "Extra" });
  await page.getByTestId("deleted-summary").click();
  await step("the overview shows the day the deleted profile is removed", () => row.getByText(/Removed for good/).waitFor());
  await shot("deleted-profiles");
  await step("letting go early removes nothing", async () => {
    await hold(row.getByRole("button", { name: "Delete now" }), 800);
    await page.waitForTimeout(500);
    return (await row.count()) === 1;
  });
  await step("holding Delete now removes it", async () => {
    await hold(row.getByRole("button", { name: "Delete now" }), 3400);
    await page.getByText(/"Extra" was removed for good\. Its files disappear .* within two days/).waitFor();
    await row.waitFor({ state: "detached" });
  });
}
if (PHASE === "held") {
  await open();
  await step("refused: the computers with a sign of the key are named", async () => {
    const t = await page.getByTestId("new-key-held").innerText();
    return list("PG_HELD").every((n) => t.includes(n)) && (await button.count()) === 0;
  });
  await step("it says what removing a computer costs", () => section.getByText(/Removing a computer stops its syncing/).waitFor());
  await shot(TAG);
}
if (PHASE === "accept") {
  await page.goto(SERVER + "/app/#/account");
  const box = page.getByTestId("pending-verifiers");
  await step("the computer without a copy is listed with a warning", () => box.getByText("Only you can vouch for this one").waitFor());
  await shot("accept-check-value");
  await step("holding Accept takes its value", async () => {
    await hold(box.getByRole("button", { name: "Accept" }), 3400);
    await box.waitFor({ state: "detached" });
  });
}
if (PHASE === "silent") {
  await open();
  await step("not offered while a computer cannot say which keys it has, and why", async () => {
    const t = await page.getByTestId("new-key-silent").innerText();
    return list("PG_SILENT").every((n) => t.includes(n + " runs an older foxsync that cannot say whether it has the key")) && (await button.count()) === 0;
  });
  await shot(TAG);
}
if (PHASE === "keystep") {
  await page.goto(await launch(need("PG_LOCAL"), "/"));
  await step("opening foxsync there leads to a new recovery key", async () => {
    const box = page.getByTestId("recovery-key");
    await box.waitFor();
    const k = (await box.innerText()).trim();
    return k.startsWith("fsrk1") && k !== need("PG_OLD_KEY");
  });
  await shot("key-step-new-key");
}
if (PHASE === "pause") {
  // a start over that cannot move (the server holds a file): the server's answers are stood in for
  let posts = 0;
  await page.route("**/app/api/start-over", (route) => {
    const post = route.request().method() === "POST";
    if (post) posts++;
    const body = post ? { ok: true, running: true } : { running: true, account_name: "x", has_key: true, can_start: false, holders: [], unknown: [], confirm: [], removed: [], deletes: [], keeps: [] };
    return route.fulfill({ contentType: "application/json", body: JSON.stringify(body) });
  });
  await page.goto(SERVER + "/app/#/account");
  await page.getByTestId("new-key-working").waitFor();
  await step("the page pauses longer and longer between its requests", async () => {
    await page.waitForTimeout(6000);
    console.log("    requests in 6 s: " + posts);
    return posts >= 2 && posts <= 6;
  });
}
if (PHASE === "startover") {
  await open();
  await step("it says what is deleted for ever", async () => {
    await section.getByText("The synced copy on the server is deleted for ever.").waitFor();
    await page.getByTestId("new-key-deletes").getByText(/Work/).waitFor();
  });
  await step("the removed computers that had the key are listed first", async () => {
    const t = await page.getByTestId("new-key-removed").innerText();
    return list("PG_REMOVED").every((n) => t.includes(n));
  });
  await step("the button is off until each computer is ticked and the account name typed", async () => {
    await section.locator("input.input").fill(need("PG_ACCOUNT"));
    if (list("PG_TICK").length && !(await button.isDisabled())) return false;
    for (const n of list("PG_TICK")) await section.locator("label.check").filter({ hasText: n }).locator("input").check();
    return !(await button.isDisabled());
  });
  await shot(TAG);
  await step("holding it deletes and says what comes next", async () => {
    await hold(button, 3400);
    await page.getByTestId("new-key-done").getByText(/makes a new recovery key/).waitFor();
  });
  await shot(TAG + "-done");
}
await step("no error in the page", async () => {
  if (errors.length) console.log("    " + errors.join(" | "));
  return errors.length === 0;
});
await browser.close();
process.exit(fail ? 1 : 0);
