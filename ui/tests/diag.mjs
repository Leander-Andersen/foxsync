// The pages of the diagnostics module (DESIGN section 101) on the real local app and website against a local Worker
// with the diagnostics database. Driven by agent/scripts/e2e-diagnostics.sh: DG_PHASE = setup | overview | admin.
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
/** Both answers: same size and look, neither chosen, neither focused; reachable and pressable with the keyboard. */
async function equalButtons(page, name) {
  await step(`${name}: two equal answers, nothing preselected`, () =>
    page.evaluate(() => {
      const [a, b] = ["diag-yes", "diag-no"].map((id) => document.querySelector(`[data-testid="${id}"]`));
      return a.className === b.className && !a.getAttribute("aria-pressed") && !b.getAttribute("aria-pressed") && document.activeElement !== a && document.activeElement !== b;
    }),
  );
}
const choiceOf = async (email) => (await (await fetch(SERVER + "/app/api/diag", { headers: { "X-Dev-Email": email } })).json()).choice;

if (PHASE === "setup") {
  // a computer that is connected and unlocked but has no profile linked: the walkthrough asks before the profiles
  const page = await newPage();
  await page.goto(await launch(need("DG_LOCAL")));
  await step("the first setup asks", () => page.getByTestId("diag-setup").waitFor());
  await equalButtons(page, "setup");
  await shot(page, "1-setup-step");
  await page.getByText("What is sent?").click();
  await shot(page, "1-setup-step-open");
  await step("nothing is stored before an answer", async () => (await choiceOf(need("DG_EMAIL"))) === null);
  await page.getByTestId("diag-no").focus();
  await page.keyboard.press("Enter");
  await step("answered with the keyboard, the setup goes on", () => page.getByTestId("diag-setup").waitFor({ state: "detached" }));
  await step("the answer is stored", async () => (await choiceOf(need("DG_EMAIL"))) === "off");
}

if (PHASE === "overview") {
  const email = need("DG_EMAIL");
  const local = await newPage();
  await local.goto(await launch(need("DG_LOCAL")));
  await step("the local app asks on the overview", () => local.getByTestId("diag-question").waitFor());
  await equalButtons(local, "overview");
  await shot(local, "2-overview-question-local");
  const web = await newPage(email);
  await web.goto(SERVER + "/app/");
  await step("the website asks on the overview", () => web.getByTestId("diag-question").waitFor());
  await shot(web, "2-overview-question-web");
  await web.getByTestId("diag-yes").click();
  await step("answered on the website, the question goes", () => web.getByTestId("diag-question").waitFor({ state: "detached" }));
  await local.reload();
  await local.getByRole("heading", { name: "Profiles", exact: true }).first().waitFor();
  await step("the local app does not ask again", async () => {
    await local.waitForTimeout(1500);
    return (await local.getByTestId("diag-question").count()) === 0;
  });
  await web.goto(SERVER + "/app/#/settings");
  await step("website settings show it on", () => web.getByTestId("diag-level-errors").and(web.locator(":checked")).waitFor({ state: "attached" }));
  await shot(web, "3-settings-web");
  await local.goto(await launch(need("DG_LOCAL"), "/settings"));
  await step("local settings show it on", () => local.getByTestId("diag-level-errors").and(local.locator(":checked")).waitFor({ state: "attached" }));
  await local.getByText(/Sent from this computer/).click();
  await shot(local, "3-settings-local");
}

if (PHASE === "admin") {
  const page = await newPage("dev@localhost");
  await page.goto(SERVER + "/app/#/admin/diagnostics");
  await step("the administrator sees the events", () => page.getByTestId("diag-groups").waitFor());
  await shot(page, "4-admin");
  await page.getByTestId("diag-filter-computer").selectOption({ index: 1 });
  await step("filtered by computer", () => page.getByTestId("diag-events").waitFor());
  await page.getByTestId("diag-server-switch").click();
  await step("switched off for the server", () => page.getByText("Nobody is asked and nothing is sent").waitFor());
  const user = await newPage(need("DG_EMAIL"));
  await user.goto(SERVER + "/app/#/settings");
  await step("the setting says so", () => user.getByTestId("diag-server-off").waitFor());
  await shot(user, "3-settings-server-off");
  await page.getByTestId("diag-server-switch").click();
  await step("switched on again", () => page.getByText("People are asked").waitFor());
}

await step("no page errors", () => errors.length === 0 || (console.log(errors.join("\n")), false));
await browser.close();
process.exit(fail ? 1 : 0);
