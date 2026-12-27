// The Mail page of the admin section at 360 and 1280 px. Driven by agent/scripts/e2e-mail.sh.
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { chromium } from "playwright";

const E = process.env;
const need = (k) => E[k] ?? (console.error("missing env " + k), process.exit(2));
const SERVER = need("ML_SERVER"), SHOTS = need("ML_SHOTS"), PART = need("ML_PART");
const PASSWORD = "made-up mail password";
let fail = 0;
const ok = (m) => console.log("  PASS: " + m);
const bad = (m, e) => (fail++, console.log("  FAIL: " + m + (e ? " -- " + String(e.message ?? e).split("\n").slice(0, 6).join(" | ") : "")));
async function step(name, fn) {
  try {
    const why = await fn();
    if (why) bad(name, why);
    else ok(name);
  } catch (e) {
    bad(name, e);
  }
}
const expect = (c, m) => {
  if (!c) throw new Error(m);
};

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
/** what only the queue writes, so the test puts it in the local database */
const sql = (q) =>
  execFileSync(path.join(need("ML_WORKER"), "node_modules/.bin/wrangler"), ["d1", "execute", "DB", "--local", "--persist-to", need("ML_STATE"), "--command", q], {
    cwd: need("ML_WORKER"),
    env: { ...E, WRANGLER_SEND_METRICS: "false" },
    stdio: "pipe",
  });

const browser = await chromium.launch({ executablePath: findChromium(), args: ["--no-sandbox"] });
const errors = [];
async function open(width) {
  const ctx = await browser.newContext({ viewport: { width, height: 900 }, extraHTTPHeaders: { "X-Dev-Email": "admin@example.org" } });
  const page = await ctx.newPage();
  page.setDefaultTimeout(20_000);
  page.on("pageerror", (e) => errors.push(String(e)));
  await page.goto(SERVER + "/app/#/admin/mail");
  await page.getByRole("form", { name: "Mail settings" }).waitFor();
  return page;
}
/** a screenshot at both widths, and nothing may scroll sideways */
async function shot(page, name) {
  for (const width of [360, 1280]) {
    await page.setViewportSize({ width, height: 900 });
    await page.screenshot({ path: path.join(SHOTS, `mail-${name}-${width}.png`), fullPage: true });
    const wide = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
    expect(wide <= 1, `${name} scrolls sideways by ${wide} px at ${width}`);
  }
  await page.setViewportSize({ width: 1280, height: 900 });
}
const field = (page, name) => page.getByLabel(name, { exact: false }).first();
const save = (page) => page.getByRole("button", { name: "Save", exact: true });
const testButton = (page) => page.getByRole("button", { name: "Send a test mail to me" });

if (PART === "nokey") {
  await step("without SETTINGS_KEY: the steps to set it (the command for a terminal among them), and the form is off", async () => {
    const page = await open(1280);
    const box = page.getByTestId("mail-no-key");
    await box.getByRole("button", { name: "Make a key" }).waitFor();
    await box.getByText("With a terminal instead").click();
    await box.getByText("npx wrangler secret put SETTINGS_KEY").waitFor();
    expect(await field(page, "Server").isDisabled(), "the server field can be typed in");
    expect(await save(page).isDisabled(), "Save can be pressed");
    await shot(page, "no-secret");
  });
} else {
  const page = await open(1280);
  await step("empty: nothing to test yet", async () => {
    await page.getByText("Not set up").waitFor();
    expect(await testButton(page).isDisabled(), "a test can be sent without settings");
    await shot(page, "empty");
  });
  await step("a name the server refuses says what to type", async () => {
    await field(page, "Server").fill("192.168.1.10");
    await field(page, "User name").fill("foxsync@example.org");
    await page.locator('input[type="password"]').fill(PASSWORD);
    await field(page, "Sender address").fill("foxsync@example.org");
    await save(page).click();
    await page.getByRole("alert").getByText("Type the server's name").waitFor();
    expect((await field(page, "Server").getAttribute("aria-invalid")) === "true", "the field is not marked");
  });
  await step("saved: the password is not shown again, only that it is saved", async () => {
    await field(page, "Server").fill("smtp.mail.example");
    await page.getByLabel("587,").check();
    await save(page).click();
    await page.getByPlaceholder("Saved, type a new one to change it").waitFor();
    expect((await page.locator('input[type="password"]').inputValue()) === "", "the password field is not empty");
    expect(!(await page.content()).includes(PASSWORD), "the password is in the page");
    await page.getByText("Not tested").waitFor();
    await shot(page, "saved");
  });
  await step("another server asks for the password again, and a test waits for the save", async () => {
    await field(page, "Server").fill("other.mail.example");
    await page.getByText("Type the password again: a saved one").waitFor();
    expect(await page.locator('input[type="password"]').evaluate((x) => x.required), "the password is not required");
    expect(await testButton(page).isDisabled(), "a test can be sent with unsaved changes");
    await field(page, "Server").fill("smtp.mail.example");
    await page.getByPlaceholder("Saved, type a new one to change it").waitFor();
  });
  await step("a failed test mail says what to do, and is remembered", async () => {
    await testButton(page).click();
    await page.getByRole("alert").getByText("The test mail was not sent").waitFor();
    await page.getByTestId("mail-last-test").getByText("Failed").waitFor();
    await page.getByText("Last test failed").first().waitFor();
    await shot(page, "test-failed");
  });
  await step("a stopped queue says why and offers to start again", async () => {
    sql("UPDATE mail_settings SET queue_error = 'login:535'");
    sql(
      "INSERT INTO invites (email, created_at, created_by, expires_at, mail_state, list_state) VALUES ('bob@example.org', 1, 'admin@example.org', 9999999999999, 'queued', 'off'), ('carol@example.org', 2, 'admin@example.org', 9999999999999, 'queued', 'off')",
    );
    await page.reload();
    const box = page.getByTestId("mail-stopped");
    await box.getByText("refused the user name or password").waitFor();
    await box.getByText("2 mails wait.").waitFor();
    await shot(page, "queue-stopped");
    await box.getByRole("button", { name: "Test and start again" }).click();
    await page.getByRole("alert").getByText("The test mail was not sent").waitFor();
    await box.waitFor();
  });
  await step("saving starts it again", async () => {
    await save(page).click();
    await page.getByTestId("mail-stopped").waitFor({ state: "detached" });
  });
  await step("a held queue says why and when it tries again", async () => {
    sql("UPDATE mail_settings SET hold_until = 9999999999999, holds = 1, hold_error = 'refused', queue_error = NULL");
    await page.reload();
    const box = page.getByTestId("mail-held");
    await box.getByText("No connection to the server").waitFor();
    await box.getByText("No mail is lost").waitFor();
    await shot(page, "queue-held");
  });
  await step("removing needs the button held", async () => {
    const button = page.getByRole("button", { name: "Hold to remove the mail settings" });
    await button.click();
    await button.waitFor();
    await button.hover();
    await page.mouse.down();
    await page.waitForTimeout(3300);
    await page.mouse.up();
    await page.getByText("Not set up").waitFor();
    expect((await field(page, "Server").inputValue()) === "", "the server is still typed in");
  });
}
if (errors.length) bad("page errors", errors.join(" | "));
await browser.close();
process.exit(fail ? 1 : 0);
