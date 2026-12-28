// The page of a foxsync:// link, answer by answer. The program is the real one (`foxsync ui` in a scratch home); what only
// a starter or an administrator's policy makes it say is put into its answer. Driven by agent/scripts/e2e-setup.sh.
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { spawn } from "node:child_process";
import { chromium } from "playwright";
import { launch } from "./launch.mjs";

const [bin, home, shots] = process.argv.slice(2);
function findChromium() {
  if (process.env.PLAYWRIGHT_CHROMIUM) return process.env.PLAYWRIGHT_CHROMIUM;
  const base = path.join(os.homedir(), ".cache", "ms-playwright");
  const dirs = fs.readdirSync(base).filter((d) => /^chromium_headless_shell-\d+$/.test(d)).sort((a, b) => parseInt(b.split("-")[1]) - parseInt(a.split("-")[1]));
  return path.join(base, dirs[0], "chrome-headless-shell-linux64", "chrome-headless-shell");
}
let failed = 0;
const want = (ok, what) => {
  if (!ok) throw new Error(what);
};
const gui = spawn(bin, ["ui", "--no-open"], { env: { ...process.env, FOXSYNC_HOME: home, FOXSYNC_NO_BROWSER: "1" }, stdio: "ignore" });
let browser;
try {
  const session = path.join(home, ".local/share/foxsync/ui-session.json");
  for (let i = 0; i < 200 && !fs.existsSync(session); i++) await new Promise((r) => setTimeout(r, 100));
  const url = JSON.parse(fs.readFileSync(session, "utf8")).url;
  const origin = new URL(url).origin;
  browser = await chromium.launch({ executablePath: findChromium() });
  const page = await browser.newPage();
  page.setDefaultTimeout(15000);
  await page.goto(await launch(url));
  await page.locator("h1,h2").first().waitFor();

  let answer = null; // null: the program's own
  await page.route(/local-api\/connect-to\?/, async (route) => {
    const res = await route.fetch();
    const plain = !new URL(route.request().url()).searchParams.get("server") && !route.request().url().includes("bad=1");
    const j = answer ? answer(await res.json(), plain) : await res.json();
    await route.fulfill({ response: res, json: j });
  });
  const show = async (hash) => {
    await page.goto("about:blank");
    await page.goto(origin + "/" + hash);
    await page.getByTestId("connect-to").waitFor();
    return page.getByTestId("connect-to").innerText();
  };
  const step = async (name, fn) => {
    try {
      answer = null;
      await fn();
      console.log("  PASS: " + name);
    } catch (e) {
      failed++;
      console.log("  FAIL: " + name + " -- " + String(e.message ?? e).split("\n")[0]);
      await page.screenshot({ path: path.join(shots, "connect-page-fail.png"), fullPage: true }).catch(() => {});
    }
  };
  const yes = page.getByTestId("connect-yes");
  const focused = () => page.evaluate(() => document.activeElement?.getAttribute("data-testid"));

  await step("a link: a website asks, the domain stands out, Cancel is the default and Connect is ordinary", async () => {
    const t = await show("#/connect-to?server=sync.example.org");
    want(t.includes("A website asks to connect this computer to") && !t.includes("administrator"), t);
    want((await page.getByTestId("connect-host").locator("strong").innerText()) === "example.org", "domain");
    want((await focused()) === "connect-no", "focus on " + (await focused()));
    want(!(await yes.getAttribute("class")).includes("primary"), "Connect is the loud button");
    await page.keyboard.press("Enter");
    await page.getByTestId("connect-to").waitFor({ state: "detached" });
  });
  await step("another alphabet is warned of", async () => {
    const t = await show("#/connect-to?server=xn--exmple-cua.org");
    want(t.includes("another alphabet"), t);
  });
  await step("an administrator's address is greyed, and only then the administrator is named", async () => {
    answer = (j) => ({ ...j, admin: true });
    const t = await show("#/connect-to?server=sync.example.org");
    want(await page.getByTestId("connect-fixed").isDisabled(), "not greyed");
    want(t.includes("Your administrator gave you this address") && !t.includes("A website asks"), t);
  });
  await step("a starter without an address: an empty field and no word of an administrator", async () => {
    answer = () => ({ state: "ask", install: true });
    const t = await show("#/connect-to");
    want(!t.includes("administrator") && (await yes.isDisabled()), t);
  });
  await step("a first start: Install is the big main button and there is no Cancel", async () => {
    answer = () => ({ state: "ask", install: true });
    const t = await show("#/connect-to");
    const cls = await yes.getAttribute("class");
    want(cls.includes("primary") && cls.includes("big") && (await yes.innerText()).trim() === "Install", cls);
    want((await page.getByTestId("connect-no").count()) === 0, "a Cancel that leads nowhere");
    want(t.includes("This installs foxsync for your account on this computer."), t);
  });
  await step("a repair is called Repair", async () => {
    answer = (j) => ({ ...j, install: true, repair: "Your foxsync does not start." });
    const t = await show("#/connect-to?server=sync.example.org");
    want(t.includes("Your foxsync does not start.") && (await yes.innerText()).trim() === "Repair", t);
  });
  for (const [name, hash, refused] of [
    ["a bad link", "#/connect-to?bad=1", null],
    ["a link the policy refuses", "#/connect-to?server=sync.example.org", { state: "policy", host: "sync.example.org", current: "a.example.org", install: true }],
  ])
    await step("on a starter " + name + " leads on without the link", async () => {
      answer = (j, plain) => (plain ? { state: "ask", install: true } : (refused ?? { ...j, install: true }));
      await show(hash);
      want((await page.getByRole("link", { name: "Open foxsync" }).count()) === 0, "Open foxsync");
      await page.getByRole("link", { name: "Go on without this link" }).click();
      await page.getByTestId("connect-address").waitFor();
    });
  await step("not_installed leads to the question", async () => {
    answer = () => ({ state: "ask", install: true });
    await page.route(/local-api\/setup\/start/, (route) => route.fulfill({ status: 400, json: { error: { code: "not_installed", message: "Install foxsync for your account first." } } }));
    await page.goto("about:blank");
    await page.goto(origin + "/#/");
    await page.getByRole("textbox").fill("https://sync.example.org");
    await page.getByRole("button", { name: "Continue" }).click();
    await page.getByTestId("connect-to").waitFor();
  });
} catch (e) {
  failed++;
  console.log("  FAIL: the link's page -- " + String(e.message ?? e).split("\n")[0]);
} finally {
  await browser?.close();
  gui.kill();
}
process.exit(failed ? 1 : 0);
