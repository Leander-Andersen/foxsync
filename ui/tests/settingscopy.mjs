// "Copy settings from a profile" in the local GUI (DESIGN section 39): pick a source and targets, preview (changes
// nothing), copy, and see the backup location. Driven by agent/scripts/e2e-settingscopy.sh (scratch profiles only).
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { chromium } from "playwright";
import { launch } from "./launch.mjs";
import { pic } from "./icons.mjs";

const E = process.env;
const need = (k) => E[k] ?? (console.error("missing env " + k), process.exit(2));
const URL_A = need("SC_URL"), SHOTS = need("SC_SHOTS"), SRC = need("SC_SRC"), T1 = need("SC_T1");
let pass = 0, fail = 0, n = 0;
const ok = (m) => (pass++, console.log("  PASS: " + m));
const bad = (m, e) => (fail++, console.log("  FAIL: " + m + (e ? " -- " + String(e.message ?? e).split("\n").slice(0, 4).join(" | ") : "")));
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
const page = await (await browser.newContext({ viewport: { width: 1100, height: 1000 } })).newPage();
page.setDefaultTimeout(30_000);
const snap = (name) => pic(page, { path: path.join(SHOTS, `sc-${String(++n).padStart(2, "0")}-${name}.png`), fullPage: true });
async function step(name, fn) {
  try {
    if ((await fn()) === false) bad(name);
    else ok(name);
  } catch (e) {
    bad(name, e);
    await snap("fail").catch(() => {});
  }
}

await page.goto(await launch(URL_A, "/settings-copy"));
await page.getByRole("heading", { name: "Copy settings from a profile" }).waitFor().catch(async (e) => {
  await snap("fail-start").catch(() => {});
  console.log("  FAIL: the page did not open: " + page.url() + " :: " + (await page.locator("body").innerText().catch(() => "")).slice(0, 300));
  process.exit(1);
});
await snap("start");
await step("the nav has a Copy settings entry", async () => (await page.locator("nav a", { hasText: "Copy settings" }).count()) > 0);
await step("Preview and Copy are disabled until a source and a target are chosen", async () => (await page.getByTestId("sc-preview").isDisabled()) && (await page.getByTestId("sc-apply").isDisabled()));
await step("extension files are off by default, the other categories on", async () =>
  !(await page.getByTestId("sc-cat-extensions").isChecked()) && (await page.getByTestId("sc-cat-layout").isChecked()) && (await page.getByTestId("sc-cat-containers").isChecked()));
await page.getByTestId("sc-from").selectOption(SRC);
await page.locator('label:has-text("Target One") input[type=checkbox]').check();
await step("Preview becomes available; Copy still needs a preview", async () => !(await page.getByTestId("sc-preview").isDisabled()) && (await page.getByTestId("sc-apply").isDisabled()));
await page.getByTestId("sc-preview").click();
await page.getByTestId("sc-preview-panel").waitFor();
await snap("preview");
await step("the preview lists changes for the target and says nothing changed yet", async () => {
  const t = await page.getByTestId("sc-preview-panel").innerText();
  return /nothing has changed yet/i.test(t) && /Target One/.test(t) && /change/.test(t);
});
await step("the preview wrote nothing", async () => !fs.existsSync(path.join(T1, "xulstore.json")));
await page.getByTestId("sc-cat-search").uncheck();
await step("changing a choice drops the preview", async () => (await page.getByTestId("sc-preview-panel").count()) === 0 && (await page.getByTestId("sc-apply").isDisabled()));
await page.getByTestId("sc-preview").click();
await page.getByTestId("sc-preview-panel").waitFor();
await page.getByTestId("sc-apply").click();
await page.getByTestId("sc-result").waitFor();
await snap("result");
await step("the result shows where the backup is", async () => /Previous files saved in/.test(await page.getByTestId("sc-result").innerText()));
await step("the layout file reached the target and search was left out", async () => fs.existsSync(path.join(T1, "xulstore.json")) && !fs.existsSync(path.join(T1, "search.json.mozlz4")));

await page.getByTestId("sc-mode-new").check();
await page.getByTestId("sc-name").fill("GUI template");
await page.getByTestId("sc-preview").click();
await page.getByTestId("sc-preview-panel").waitFor();
await step("a new-profile preview creates nothing", async () => !fs.readFileSync(path.join(path.dirname(SRC), "profiles.ini"), "utf8").includes("GUI template"));
await page.getByTestId("sc-apply").click();
await page.getByTestId("sc-result").waitFor();
await snap("new-profile");
await step("the new profile exists", async () => (await page.getByTestId("sc-result").innerText()).includes("GUI template"));

await browser.close();
console.log(`== ${pass} passed, ${fail} failed`);
process.exit(fail ? 1 : 0);
