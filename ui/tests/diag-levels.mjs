// The three levels of the diagnostics (DESIGN section 101): the administrator asks, the person answers with the slider,
// the steps of a sync show on the administrator's page. Driven by agent/scripts/e2e-diagnostics.sh: DG_PHASE = ask |
// person | local | timeline.
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { chromium } from "playwright";
import { launch } from "./launch.mjs";
import { pic } from "./icons.mjs";

const need = (k) => process.env[k] ?? (console.error("missing env " + k), process.exit(2));
const SERVER = need("DG_SERVER"), PHASE = need("DG_PHASE"), SHOTS = need("DG_SHOTS");
fs.mkdirSync(SHOTS, { recursive: true });

let fail = 0;
function findChromium() {
  if (process.env.PLAYWRIGHT_CHROMIUM) return process.env.PLAYWRIGHT_CHROMIUM;
  const base = path.join(os.homedir(), ".cache", "ms-playwright");
  const dirs = fs.readdirSync(base).filter((d) => /^chromium_headless_shell-\d+$/.test(d)).sort((a, b) => parseInt(b.split("-")[1]) - parseInt(a.split("-")[1]));
  return path.join(base, dirs[0], "chrome-headless-shell-linux64", "chrome-headless-shell");
}
const browser = await chromium.launch({ executablePath: findChromium(), args: ["--no-sandbox"] });
const errors = [];
async function newPage(email) {
  const page = await browser.newPage({ viewport: { width: 1280, height: 900 }, ...(email ? { extraHTTPHeaders: { "X-Dev-Email": email } } : {}) });
  page.setDefaultTimeout(20_000);
  page.on("pageerror", (e) => errors.push(e.message));
  return page;
}
async function step(name, fn) {
  try {
    if ((await fn()) === false) throw new Error("not true");
    console.log("  PASS: " + name);
  } catch (e) {
    fail++;
    console.log("  FAIL: " + name + " -- " + String(e.message ?? e).split("\n").slice(0, 4).join(" | "));
  }
}
/** Desktop and narrow phone; on the phone nothing may be wider than the screen. */
async function shot(page, n) {
  for (const width of [1280, 360]) {
    await page.setViewportSize({ width, height: width > 500 ? 900 : 780 });
    await page.waitForTimeout(250);
    await pic(page, { path: path.join(SHOTS, `${n}-${width}.png`), fullPage: true });
  }
  await step(`${n}: fits 360 px`, () => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth));
  await page.setViewportSize({ width: 1280, height: 900 });
}

if (PHASE === "ask") {
  const page = await newPage("dev@localhost");
  await page.goto(SERVER + "/app/#/admin/diagnostics");
  const row = page.getByTestId("diag-accounts").locator("tr", { hasText: need("DG_EMAIL").split("@")[0] });
  await step("the administrator sees the person's level", () => row.getByText("Errors", { exact: true }).waitFor());
  await row.getByRole("button", { name: "Ask for Detailed" }).click();
  await step("asked, and it can be taken back", () => row.getByRole("button", { name: "Take the question back" }).waitFor());
  await shot(page, "5-admin-asked");
}

if (PHASE === "person") {
  const page = await newPage(need("DG_EMAIL"));
  await page.goto(SERVER + "/app/");
  await step("the overview shows the question", () => page.getByTestId("diag-request").waitFor());
  await shot(page, "6-overview-request");
  await page.goto(SERVER + "/app/#/settings");
  await step("the slider is at Errors", () => page.getByTestId("diag-level-errors").isChecked());
  await shot(page, "7-settings-errors");
  await page.getByTestId("diag-level-errors").focus();
  await page.keyboard.press("ArrowRight");
  await step("the arrow moves to Detailed and saves nothing yet", async () => {
    if (!(await page.getByTestId("diag-level-detailed").isChecked())) return false;
    const s = await (await fetch(SERVER + "/app/api/diag", { headers: { "X-Dev-Email": need("DG_EMAIL") } })).json();
    return s.level === "errors";
  });
  await step("what is added is said", () => page.getByTestId("diag-level-text").getByText("7 days", { exact: false }).waitFor());
  await shot(page, "8-settings-picked");
  await page.getByTestId("diag-save").press("Enter");
  await step("Detailed until a day", () => page.getByTestId("diag-until").waitFor());
  await step("the question is gone", async () => (await page.getByTestId("diag-request").count()) === 0);
  await shot(page, "9-settings-detailed");
}

if (PHASE === "local") {
  const page = await newPage();
  await page.goto(await launch(need("DG_LOCAL"), "/settings"));
  const radio = (l) => page.getByTestId("diag-level-" + l);
  const save = page.getByTestId("diag-save");
  await step("local settings: Errors is chosen and Save waits for a change", async () => (await radio("errors").isChecked()) && (await save.isDisabled()));
  await shot(page, "11-local-errors");
  await radio("detailed").check();
  await step("local settings: a changed level can be saved", () => save.isEnabled());
  await shot(page, "12-local-picked");
  await save.click();
  await step("local settings: Detailed is saved", () => page.getByTestId("diag-until").waitFor());
  await page.reload();
  await step("local settings: and still there after a reload", () => radio("detailed").and(page.locator(":checked")).waitFor({ state: "attached" }));
  await radio("errors").check();
  await save.click();
  await step("local settings: back to Errors", async () => {
    // the line "Detailed until" goes as soon as Errors is picked: only the message says that it is saved
    await page.getByText("Diagnostics: errors only.").waitFor();
    await page.reload();
    await radio("errors").and(page.locator(":checked")).waitFor({ state: "attached" });
  });
  await page.setViewportSize({ width: 360, height: 780 });
  await step("on a phone each choice is 44 px high to touch", async () => (await page.locator(".levels-track label").first().boundingBox()).height >= 44);
}

if (PHASE === "timeline") {
  const page = await newPage("dev@localhost");
  await page.goto(SERVER + "/app/#/admin/diagnostics");
  await step("the steps of a sync are listed", () => page.getByTestId("diag-timeline").getByText("Read the profile").first().waitFor());
  await page.getByTestId("diag-filter-level").selectOption("detailed");
  await step("filtered by level", () => page.getByTestId("diag-timeline").waitFor());
  await page.getByTestId("diag-filter-step").selectOption("upload");
  await step("filtered by step", async () => {
    await page.getByTestId("diag-timeline").getByText("Read the profile").first().waitFor({ state: "detached" });
    await page.getByTestId("diag-timeline").getByText("Upload").first().waitFor();
  });
  await page.getByTestId("diag-filter-step").selectOption("");
  await page.getByTestId("diag-timeline").getByText("Read the profile").first().waitFor();
  await shot(page, "10-admin-timeline");
}

await step("no page errors", () => errors.length === 0 || (console.log(errors.join("\n")), false));
await browser.close();
process.exit(fail ? 1 : 0);
