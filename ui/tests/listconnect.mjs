// Connecting the Cloudflare login list on the Invitations page, by keyboard, at 1280 and 360 px
// (agent/scripts/e2e-connect.sh: a local worker and a made-up Cloudflare). LC_PHASE: nokey, connect, secrets.
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { chromium } from "playwright";
import { pic } from "./icons.mjs";

const E = process.env;
const need = (k) => E[k] ?? (console.error("missing env " + k), process.exit(2));
const SERVER = need("LC_SERVER"), SHOTS = need("LC_SHOTS"), PHASE = need("LC_PHASE"), TOKEN = need("LC_TOKEN"), REVOKED = need("LC_REVOKED");
let pass = 0, fail = 0;
async function step(name, fn) {
  try {
    const why = await fn();
    if (why) (fail++, console.log(`  FAIL: ${name} -- ${why}`));
    else (pass++, console.log("  PASS: " + name));
  } catch (e) {
    fail++;
    console.log(`  FAIL: ${name} -- ${String(e.message ?? e).split("\n").slice(0, 4).join(" | ")}`);
  }
}
function findChromium() {
  if (E.PLAYWRIGHT_CHROMIUM) return E.PLAYWRIGHT_CHROMIUM;
  const base = path.join(os.homedir(), ".cache", "ms-playwright");
  const dirs = fs.readdirSync(base).filter((d) => /^chromium_headless_shell-\d+$/.test(d)).sort((a, b) => parseInt(b.split("-")[1]) - parseInt(a.split("-")[1]));
  if (!dirs.length) throw new Error("no cached headless Chromium in " + base);
  return path.join(base, dirs[0], "chrome-headless-shell-linux64", "chrome-headless-shell");
}
const browser = await chromium.launch({ executablePath: findChromium(), args: ["--no-sandbox"] });
const errors = [];
async function open(width) {
  const ctx = await browser.newContext({ viewport: { width, height: 900 } });
  const page = await ctx.newPage();
  page.setDefaultTimeout(30_000);
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("console", (m) => m.type() === "error" && !m.text().startsWith("Failed to load resource") && errors.push(m.text()));
  await page.goto(SERVER + "/app/#/admin/invites");
  await page.getByTestId("list-connection").waitFor();
  return page;
}
const shot = async (page, name) => {
  await pic(page, { path: path.join(SHOTS, `${name}-${page.viewportSize().width}.png`), fullPage: true });
  return page.evaluate(() => (document.documentElement.scrollWidth - window.innerWidth > 1 ? `scrolls sideways by ${document.documentElement.scrollWidth - window.innerWidth} px` : ""));
};
const press = (page, name) => page.getByRole("button", { name, exact: true }).press("Enter");
const hold = async (page, name) => {
  await page.getByRole("button", { name }).focus();
  await page.keyboard.down("Space");
  await page.waitForTimeout(3300);
  await page.keyboard.up("Space");
};
const giveToken = async (page) => {
  await page.getByLabel("Token", { exact: true }).fill(TOKEN);
  await page.getByLabel("Token", { exact: true }).press("Enter");
  await page.getByRole("group", { name: "The list of people" }).waitFor();
};

for (const width of [1280, 360]) {
  const page = await open(width);
  if (PHASE === "nokey") {
    await step(`${width}px: without SETTINGS_KEY the key box comes first`, async () => {
      await press(page, "Connect Cloudflare");
      await page.getByTestId("key-setup").waitFor();
      return shot(page, "no-settings-key");
    });
  }
  if (PHASE === "connect") {
    await step(`${width}px: not connected`, async () => {
      await page.getByRole("button", { name: "Connect Cloudflare" }).waitFor();
      return shot(page, "not-connected");
    });
    await step(`${width}px: token, list, connected and checked, by keyboard`, async () => {
      await press(page, "Connect Cloudflare");
      await giveToken(page);
      const why = await shot(page, "choose-list");
      // the first width makes the list, the second finds it
      await page.getByRole("radio", { name: width === 1280 ? /Make a new list/ : /^foxsync-people/ }).press("Space");
      await press(page, "Connect");
      await page.getByText("Connected to the list foxsync-people.").waitFor();
      await page.getByRole("heading", { name: /missing on the list/ }).or(page.getByText("Nobody is missing.")).waitFor();
      await page.getByText(/The token ends in \d days?/).waitFor();
      return why || shot(page, "connected");
    });
    await step(`${width}px: a refused token is said, with the way out`, async () => {
      fs.writeFileSync(REVOKED, "");
      try {
        await press(page, "Check now");
        await page.getByText("Make a new one and press Change below.").waitFor();
        return await shot(page, "token-refused");
      } finally {
        fs.rmSync(REVOKED);
      }
    });
    await step(`${width}px: another list, and what stays on the old one`, async () => {
      // the answer of this check, not what the page showed before it
      await Promise.all([page.waitForResponse((r) => r.url().endsWith("/access-list/check") && r.ok()), press(page, "Check now")]);
      await page.locator('button:has-text("Check now"):enabled').waitFor();
      const add = page.getByRole("button", { name: /^Add \d+ to the list$/ });
      await add.or(page.getByText("Nobody is missing.")).waitFor();
      if (await add.count()) await add.press("Enter");
      await page.getByText("Nobody is missing.").waitFor();
      await press(page, "Change");
      await giveToken(page);
      await page.getByRole("radio", { name: /^staff/ }).press("Space");
      await press(page, "Connect");
      await page.getByText("Connected to the list staff.").waitFor();
      // only the first width added entries itself: after "forget" they count as anybody's
      if (width !== 1280) return shot(page, "changed-list");
      await page.getByTestId("former-list").waitFor();
      const why = await shot(page, "changed-list");
      await hold(page, "Hold to forget");
      await page.getByTestId("former-list").waitFor({ state: "detached" });
      return why;
    });
    await step(`${width}px: disconnected by holding`, async () => {
      await hold(page, "Hold to disconnect");
      await page.getByRole("button", { name: "Connect Cloudflare" }).waitFor();
      return shot(page, "disconnected");
    });
    // the command line is asked about a connected server afterwards
    if (width === 360)
      await step("connected again for the command line", async () => {
        await press(page, "Connect Cloudflare");
        await giveToken(page);
        await page.getByRole("radio", { name: /^foxsync-people/ }).press("Space");
        await press(page, "Connect");
        await page.getByText("Connected to the list foxsync-people.").waitFor();
      });
  }
  if (PHASE === "secrets") {
    await step(`${width}px: the Worker secrets win, and the page says so`, async () => {
      await page.getByText("set up with the three Worker secrets").waitFor();
      if (await page.getByRole("button", { name: /Connect Cloudflare|^Change$|Hold to disconnect/ }).count()) return "there is a button to change the connection";
      await page.getByText("Move it in here").press("Enter");
      await page.getByText("Nothing moves by itself.").waitFor();
      return shot(page, "secrets");
    });
  }
  await page.context().close();
}
if (errors.length) (fail++, console.log("  FAIL: errors in the page: " + errors.slice(0, 3).join(" | ")));
await browser.close();
console.log(`listconnect (${PHASE}): ${pass} passed, ${fail} failed`);
process.exit(fail ? 1 : 0);
