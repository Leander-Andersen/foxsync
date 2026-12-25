// The website's two components of DESIGN section 93 against a real Worker, on the harness page (tests/purge-harness).
// Driven by agent/scripts/e2e-startover.sh: PG_PHASE = deletenow | held | startover.
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { chromium } from "playwright";

const need = (k) => process.env[k] ?? (console.error("missing env " + k), process.exit(2));
const SERVER = need("PG_SERVER"), DIST = need("PG_DIST"), PHASE = need("PG_PHASE"), SHOTS = need("PG_SHOTS");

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
const page = await browser.newPage({ viewport: { width: 900, height: 900 } });
page.setDefaultTimeout(30_000);
const errors = [];
page.on("pageerror", (e) => errors.push(e.message));
page.on("console", (m) => m.type() === "error" && errors.push(m.text()));
// the harness is served under /app/ with the Worker's policy for pages; api/... goes to the Worker itself
const CSP = "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'";
await page.route(
  (u) => u.pathname === "/app/harness.html" || (u.pathname.startsWith("/app/assets/") && fs.existsSync(path.join(DIST, u.pathname.slice(5)))),
  (route) => {
    const p = new URL(route.request().url()).pathname;
    const file = p === "/app/harness.html" ? "index.html" : p.slice(5);
    const type = file.endsWith(".js") ? "text/javascript" : file.endsWith(".css") ? "text/css" : "text/html";
    return route.fulfill({ body: fs.readFileSync(path.join(DIST, file)), headers: { "content-type": type, "content-security-policy": CSP } });
  },
);
async function hold(button, ms) {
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
    await page.screenshot({ path: path.join(SHOTS, `fail-${PHASE}.png`), fullPage: true }).catch(() => {});
  }
}
const shot = (n) => page.screenshot({ path: path.join(SHOTS, n + ".png"), fullPage: true });
await page.goto(SERVER + "/app/harness.html");

if (PHASE === "deletenow") {
  const row = page.getByTestId("deleted-row").filter({ hasText: "Extra" });
  await step("the deleted profile shows the day it is removed", () => row.getByText(/Removed for good on/).waitFor());
  await shot("deleted-row");
  await step("letting go early removes nothing", async () => {
    await hold(row.getByRole("button", { name: "Delete now" }), 800);
    await page.waitForTimeout(500);
    return (await row.count()) === 1;
  });
  await step("holding Delete now removes it", async () => {
    await hold(row.getByRole("button", { name: "Delete now" }), 3400);
    await page.getByText('"Extra" was removed for good.').waitFor();
    await row.waitFor({ state: "detached" });
  });
}
if (PHASE === "held") {
  await step("with a computer that has the key it is refused, and the computer is named", async () => {
    await page.getByText("Lost your recovery key?").click();
    await page.getByTestId("new-key-held").getByText(/machine-A/).waitFor();
    return (await page.getByRole("button", { name: "Delete and start over" }).count()) === 0;
  });
  await shot("key-held");
}
if (PHASE === "startover") {
  const button = page.getByRole("button", { name: "Delete and start over" });
  await step("it says what is deleted for ever", async () => {
    await page.getByText("Lost your recovery key?").click();
    await page.getByText("The synced copy on the server is deleted for ever.").waitFor();
    await page.getByTestId("new-key-deletes").getByText(/Work/).waitFor();
  });
  await step("the button is off until the account name is typed", async () => {
    if (!(await button.isDisabled())) return false;
    await page.getByTestId("new-key").locator("input").fill(need("PG_ACCOUNT"));
    await shot("start-over");
    return !(await button.isDisabled());
  });
  await step("holding it deletes and says what comes next", async () => {
    await hold(button, 3400);
    await page.getByTestId("new-key-done").getByText(/makes a new recovery key/).waitFor();
    await shot("start-over-done");
  });
}
await step("no error in the page", async () => {
  if (errors.length) console.log("    " + errors.join(" | "));
  return errors.length === 0;
});
await browser.close();
process.exit(fail ? 1 : 0);
