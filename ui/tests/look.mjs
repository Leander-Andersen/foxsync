// 0.10.5 look conflicts in the local GUI: the grouped "Profile look" card on Conflicts shows both looks and
// "Use the Firefox look for all" swaps them (in-page confirmation). Driven by agent/scripts/e2e-look.sh.
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { chromium } from "playwright";
import { launch } from "./launch.mjs";
import { pic } from "./icons.mjs";

const E = process.env;
const need = (k) => E[k] ?? (console.error("missing env " + k), process.exit(2));
const URL_B = need("LOOK_URL"), SHOTS = need("LOOK_SHOTS");
let pass = 0, fail = 0, shot = 0, page;
const ok = (m) => (pass++, console.log("  PASS: " + m));
const bad = (m, e) => (fail++, console.log("  FAIL: " + m + (e ? " -- " + String(e.message ?? e).split("\n").slice(0, 4).join(" | ") : "")));
async function step(name, fn) {
  try {
    if ((await fn()) === false) bad(name);
    else ok(name);
  } catch (e) {
    bad(name, e);
    await page?.screenshot({ path: path.join(SHOTS, `fail-${String(++shot).padStart(2, "0")}.png`), fullPage: true }).catch(() => {});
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
const snap = (name) => pic(page, { path: path.join(SHOTS, `${String(++shot).padStart(2, "0")}-${name}.png`), fullPage: true });

const browser = await chromium.launch({ executablePath: findChromium(), args: ["--no-sandbox"] });
for (const width of [390, 1100]) {
  const ctx = await browser.newContext({ viewport: { width, height: 900 } });
  page = await ctx.newPage();
  page.setDefaultTimeout(30_000);
  let dialogs = 0;
  page.on("dialog", (d) => (dialogs++, d.dismiss()));
  await page.goto(await launch(URL_B));
  await page.goto(page.url().split("#")[0] + "#/conflicts");
  if (width === 390) {
    await step("phone width: the look card fits without sideways scrolling", async () => {
      await page.getByTestId("look-conflicts").waitFor();
      await snap("look-conflicts-phone");
      return await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1);
    });
    await ctx.close();
    continue;
  }
  await step("Conflicts shows one grouped 'Profile look' card with both looks", async () => {
    const card = page.getByTestId("look-conflicts");
    await card.waitFor();
    await card.getByText("Icon: flower").waitFor();
    await card.getByText("Icon: book").waitFor();
    await card.getByText("Theme: Dark").waitFor();
    await card.getByText("From Firefox on machine-B").waitFor();
    await snap("look-conflicts");
    return (await page.getByTestId("look-conflict").count()) === 1;
  });
  await step("'Use the Firefox look for all' asks in the page, then sets the look", async () => {
    await page.getByTestId("look-all-firefox").click();
    const dlg = page.locator("dialog[open]");
    await dlg.getByText("Every copy of this profile").waitFor();
    await dlg.getByRole("button", { name: "Set the look" }).click();
    await page.getByText(/1 profile look set/).waitFor({ timeout: 60_000 });
    await page.getByTestId("look-conflicts").waitFor({ state: "detached", timeout: 30_000 });
    await snap("look-resolved");
    return dialogs === 0;
  });
  await ctx.close();
}
await browser.close();
console.log(`== ${pass} passed, ${fail} failed`);
process.exit(fail ? 1 : 0);
