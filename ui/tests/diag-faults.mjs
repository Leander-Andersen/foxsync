// The diagnostics pages when something fails (DESIGN section 101): an answer that cannot be saved must not hold up the
// setup, the administrator's switch is there when the lists fail, times read as on other pages. Driven by
// agent/scripts/e2e-diag-faults.sh.
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { chromium } from "playwright";
import { launch } from "./launch.mjs";
import { pic } from "./icons.mjs";

const need = (k) => process.env[k] ?? (console.error("missing env " + k), process.exit(2));
const SERVER = need("DG_SERVER"), SHOTS = need("DG_SHOTS");
fs.mkdirSync(SHOTS, { recursive: true });
function findChromium() {
  if (process.env.PLAYWRIGHT_CHROMIUM) return process.env.PLAYWRIGHT_CHROMIUM;
  const base = path.join(os.homedir(), ".cache", "ms-playwright");
  const dirs = fs.readdirSync(base).filter((d) => /^chromium_headless_shell-\d+$/.test(d)).sort((a, b) => parseInt(b.split("-")[1]) - parseInt(a.split("-")[1]));
  return path.join(base, dirs[0], "chrome-headless-shell-linux64", "chrome-headless-shell");
}
const browser = await chromium.launch({ executablePath: findChromium(), args: ["--no-sandbox"] });
const errors = [];
let fail = 0;
async function newPage(email) {
  const page = await browser.newPage({ viewport: { width: 1280, height: 900 }, ...(email ? { extraHTTPHeaders: { "X-Dev-Email": email } } : {}) });
  page.setDefaultTimeout(15_000);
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
const shot = (page, n) => pic(page, { path: path.join(SHOTS, n + ".png"), fullPage: true });
const broken = { status: 502, contentType: "application/json", body: '{"error":"server_error","message":"The server had a problem."}' };

// the diagnostics database takes no writes; everything else of the server works
const setup = await newPage();
await setup.route("**/local-api/diag/choice", (r) => r.fulfill(broken));
await setup.goto(await launch(need("DG_LOCAL")));
await setup.getByTestId("diag-setup").waitFor();
await step("who sees it is said without opening anything", () => setup.getByTestId("diag-who").getByText("name of the computer and of your account").waitFor());
await step("conflicts are named", async () => {
  await setup.getByText("What is sent?").click();
  await setup.getByTestId("diag-what").getByText("what kind of thing it was").waitFor();
});
await shot(setup, "1-setup-texts-1280");
await step("no way past the question before an answer was tried", async () => (await setup.getByTestId("diag-later").count()) === 0);
await setup.getByTestId("diag-no").click();
await step("after a failed save the setup offers to go on", () => setup.getByTestId("diag-later").waitFor());
await shot(setup, "5-setup-save-failed-1280");
await setup.setViewportSize({ width: 360, height: 780 });
await shot(setup, "5-setup-save-failed-360");
await step("fits 360 px", () => setup.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth));
await setup.setViewportSize({ width: 1280, height: 900 });
await step("and goes on", async () => {
  await setup.getByTestId("diag-later").click();
  await setup.getByTestId("diag-setup").waitFor({ state: "detached" });
});

const admin = await newPage("dev@localhost");
await admin.goto(SERVER + "/app/#/admin/diagnostics");
await step("the administrator sees the events", () => admin.getByTestId("diag-events").waitFor());
await step("the headings Times stay in one line", () =>
  admin.evaluate(() => [...document.querySelectorAll('[data-testid^="diag-"] th')].filter((h) => h.textContent === "Times").every((h) => h.getClientRects().length === 1 && h.offsetHeight < 2 * parseFloat(getComputedStyle(h).lineHeight))));
await step("times read as on other pages, not as UTC text", async () => (await admin.getByTestId("diag-events").locator("time").count()) > 0 && !/\bUTC\b/.test(await admin.getByTestId("diag-events").evaluate((e) => {
  // what is seen: the exact time with its zone is there for screen readers only
  const seen = e.cloneNode(true);
  seen.querySelectorAll(".sr").forEach((x) => x.remove());
  return seen.textContent;
})));
await shot(admin, "4-admin-1280");

await admin.route(/\/app\/api\/admin\/diag(\?|$)/, (r) => (r.request().method() === "GET" ? r.fulfill(broken) : r.continue()));
await admin.reload();
await step("the switch is there when the lists cannot be read", () => admin.getByTestId("diag-server-switch").waitFor());
await shot(admin, "6-admin-lists-fail-1280");
await step("and switches", async () => {
  await admin.getByTestId("diag-server-switch").click();
  await admin.getByText("Nobody is asked and nothing is sent").waitFor();
  await admin.getByTestId("diag-server-switch").click();
  await admin.getByText("People are asked").waitFor();
});

await step("no page errors", () => errors.length === 0 || (console.log(errors.join("\n")), false));
await browser.close();
process.exit(fail ? 1 : 0);
