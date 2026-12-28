// What people see while setting up and looking after their computers. Driven by agent/scripts/e2e-ux-setup.sh.
// The steps run in order; the last one stops the server.
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { spawn, spawnSync } from "node:child_process";
import { chromium } from "playwright";
import { launch } from "./launch.mjs";
import { pic } from "./icons.mjs";

const E = process.env;
const need = (k) => E[k] ?? (console.error("missing env " + k), process.exit(2));
const SERVER = need("UXS_SERVER"), SHOTS = need("UXS_SHOTS"), URLA = need("UXS_URLA"), URLC = need("UXS_URLC"), URLD = need("UXS_URLD");
const HOMEA = need("UXS_HOMEA"), PA = need("UXS_PA"), LID = need("UXS_LID"), WORKER = need("UXS_WORKER");
const OWNER = "dev@localhost";
const SIZES = [["360", { width: 360, height: 780 }], ["1280", { width: 1280, height: 900 }]];

let shot = 0, pass = 0, fail = 0;
const pages = [];
async function step(name, fn) {
  try {
    if ((await fn()) === false) throw new Error("returned false");
    pass++;
    console.log("  PASS: " + name);
  } catch (e) {
    fail++;
    console.log("  FAIL: " + name + " -- " + String(e.message ?? e).split("\n").slice(0, 6).join(" | "));
    for (const [i, p] of pages.entries()) await p.screenshot({ path: path.join(SHOTS, `fail-${++shot}-page${i}.png`), fullPage: true }).catch(() => {});
  }
}
const need_ = (cond, what) => {
  if (!cond) throw new Error(what);
};
const web = async (p, init = {}, email = OWNER) => (await fetch(SERVER + p, { ...init, headers: { "X-Dev-Email": email, "Content-Type": "application/json", Origin: SERVER } })).json();
const devices = async () => (await web("/app/api/devices")).devices;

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
async function newPage(email) {
  const ctx = await browser.newContext({ viewport: SIZES[1][1], ...(email ? { extraHTTPHeaders: { "X-Dev-Email": email } } : {}) });
  const page = await ctx.newPage();
  page.setDefaultTimeout(30_000);
  pages.push(page);
  return page;
}
/** a picture at 360 and at 1280; neither may scroll sideways */
async function look(page, name) {
  for (const [w, size] of SIZES) {
    await page.setViewportSize(size);
    await pic(page, { path: path.join(SHOTS, `${String(++shot).padStart(2, "0")}-${name}-${w}.png`), fullPage: true });
    const over = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
    need_(over <= 1, `${name} scrolls sideways at ${w}px by ${over}`);
  }
}
const text = (page) => page.locator("body").innerText();
const local = async (page, url, route) => page.goto(await launch(url, route));

const owner = await newPage(OWNER);
const a = await newPage();
const c = await newPage();

await step("sign-up: plain words first, then the question is asked and Check again answers", async () => {
  const p = await newPage("newperson@example.org");
  await p.goto(SERVER + "/app/");
  await p.getByText("You do not have an account yet.").waitFor();
  need_(!(await p.getByText("An invitation is for one address").isVisible()), "the invitation case is not behind its heading");
  await look(p, "signup");
  await p.getByRole("button", { name: "Ask for an account" }).focus();
  await p.keyboard.press("Enter");
  await p.getByText("We have asked. An administrator has to say yes.").waitFor();
  await p.getByRole("button", { name: "Check again" }).click();
  await p.getByText(/Still waiting \(checked \d{1,2}:\d\d/).waitFor();
  await look(p, "signup-waiting");
  await web("/app/api/admin/signups/newperson@example.org/deny", { method: "POST", body: "{}" });
  await p.reload();
  const again = p.getByRole("button", { name: /You can ask again (today|tomorrow) at \d{1,2}[:.]\d\d/ });
  await again.waitFor();
  await look(p, "signup-denied");
  return again.isDisabled();
});

let fp = "";
await step("connecting from the link: one question with Yes and No, no field to type in", async () => {
  await local(c, URLC);
  const href = await c.getByTestId("approve-link").getAttribute("href");
  await c.getByTestId("computer-name").fill("Laptop");
  await c.getByRole("button", { name: "Use this name (new code)" }).click();
  await c.waitForFunction((h) => document.querySelector('[data-testid="approve-link"]')?.getAttribute("href") !== h, href);
  await look(c, "setup-connect");
  await owner.goto(await c.getByTestId("approve-link").getAttribute("href"));
  await owner.getByRole("heading", { name: "Is this your computer?" }).waitFor();
  await owner.getByTestId("enroll-preview").getByText("Laptop").waitFor();
  need_((await owner.getByLabel("Code").count()) === 0, "there is a field for the code that came with the link");
  need_(!(await owner.getByTestId("enroll-fingerprint").isVisible()), "the long code is not behind Details");
  await look(owner, "approve-from-link");
  await owner.getByRole("button", { name: /^Yes, connect it( to my account)?$/ }).focus();
  await owner.keyboard.press("Enter");
  await owner.getByText("Laptop is connected.").waitFor();
  return (await devices()).some((d) => d.name === "Laptop");
});

await step("the key step: no code of the sharing computer here, and a way on for someone who has neither", async () => {
  await c.getByTestId("fingerprint").waitFor();
  fp = (await c.getByTestId("fingerprint").innerText()).trim();
  const link = await c.getByTestId("start-over-link").getAttribute("href");
  need_(link === SERVER + "/app/#/account?lost=key", "start over link: " + link);
  await look(c, "setup-key");
  await owner.goto(link);
  await owner.getByTestId("new-key").waitFor();
  need_(await owner.getByTestId("new-key").evaluate((el) => el.open), "the way to start over is not open");
  return true;
});

await step("removing the only computer with the key says so and waits for the answer", async () => {
  const b = (await devices()).find((d) => d.name === "machine-B");
  await owner.goto(SERVER + "/app/#/devices");
  await owner.getByRole("row", { name: /machine-B/ }).getByRole("button", { name: "Remove…" }).click();
  let dlg = owner.getByRole("dialog");
  await dlg.getByText("It stops syncing at once.").waitFor();
  need_((await dlg.getByTestId("only-key").count()) === 0, "a warning although another computer has the key");
  await dlg.getByRole("button", { name: "Cancel" }).click();
  await web(`/app/api/devices/${b.id}`, { method: "DELETE" });
  await owner.reload();
  await owner.getByRole("row", { name: /machine-A/ }).getByRole("button", { name: "Remove…" }).click();
  dlg = owner.getByRole("dialog");
  await dlg.getByTestId("only-key").waitFor();
  const go = dlg.getByRole("button", { name: "Remove computer" });
  need_(await go.isDisabled(), "Remove is possible without an answer");
  await look(owner, "remove-only-computer");
  await dlg.getByLabel("I have the recovery key, or I do not need the synced copy.").check();
  need_(await go.isEnabled(), "Remove stays off after the answer");
  await dlg.getByRole("button", { name: "Cancel" }).click();
  return true;
});

await step("a computer can be renamed on the website and in the app", async () => {
  await owner.getByRole("button", { name: "Rename Laptop" }).click();
  await owner.getByRole("dialog").getByTestId("rename-computer").fill("Old laptop");
  await owner.getByRole("dialog").getByRole("button", { name: "Save name" }).click();
  await owner.getByRole("row", { name: /Old laptop/ }).waitFor();
  await local(a, URLA, "/devices");
  await a.getByRole("row", { name: /machine-A/ }).getByText("This computer").waitFor();
  await a.getByRole("button", { name: "Rename Old laptop" }).click();
  await a.getByRole("dialog").getByTestId("rename-computer").fill("Laptop");
  await a.getByRole("dialog").getByRole("button", { name: "Save name" }).click();
  await a.getByRole("row", { name: /^Laptop/ }).waitFor();
  return (await devices()).some((d) => d.name === "Laptop" && !d.revoked_at);
});

await step("sharing the key: the code stays in view until it has been typed on the other computer", async () => {
  await a.getByRole("button", { name: "Share key…" }).click();
  const dlg = a.getByRole("dialog");
  await dlg.getByText("Give Laptop access to your profiles?").waitFor();
  await dlg.getByLabel("Code shown on Laptop").fill(fp);
  await look(a, "share-dialog");
  await dlg.getByRole("button", { name: "Share key", exact: true }).click();
  const code = (await a.getByTestId("share-codes").locator("code").first().innerText()).trim();
  await local(a, URLA, "/devices");
  await a.getByTestId("waiting-code").getByText(code).waitFor();
  await look(a, "devices-waiting-for-code");
  await c.getByTestId("offer-input").waitFor({ timeout: 60_000 });
  need_(!(await text(c)).includes(code), "the new computer shows the code that has to be typed on it");
  await look(c, "setup-type-code");
  await c.getByTestId("offer-input").fill(code);
  await c.getByTestId("offer-confirm").click();
  await c.getByRole("heading", { name: "Choose what to sync" }).waitFor({ timeout: 60_000 });
  return true;
});

await step("choosing what to sync: a profile of its own is chosen beforehand and Start works at once", async () => {
  const g = c.getByRole("group", { name: "Main profile" });
  need_(await g.getByLabel("Add it as a separate Firefox profile").isChecked(), "no separate profile chosen beforehand");
  need_(!(await c.getByLabel("Sync default").isChecked()), "what is here is ticked beforehand");
  need_(!(await text(c)).includes("Waterfox profile"), "a browser that is not here is offered");
  await look(c, "setup-choose");
  return c.getByRole("button", { name: "Start syncing" }).isEnabled();
});

await step("bringing a version back: the dialog notices by itself that the browser was closed", async () => {
  const sleeper = spawn("sleep", ["300"]);
  fs.symlinkSync("127.0.0.1:+" + sleeper.pid, path.join(PA, "lock"));
  await local(a, URLA, "/profile/" + LID);
  const older = a.getByTestId("version").nth(1);
  await older.locator("summary").click();
  await older.getByTestId("bring-back-here").click();
  const dlg = a.getByRole("dialog");
  await dlg.getByText("Firefox is open").waitFor();
  sleeper.kill();
  fs.rmSync(path.join(PA, "lock"));
  await dlg.getByTestId("browser-closed").waitFor({ timeout: 15_000 });
  await look(a, "restore-closed");
  await dlg.getByRole("button", { name: "Bring it back here" }).hover();
  await a.mouse.down();
  await a.waitForTimeout(3300);
  await a.mouse.up();
  await a.getByText("Brought back here. The files from before are saved as a backup.", { exact: false }).waitFor({ timeout: 60_000 });
  return true;
});

await step("without the server: plain words, the profiles of this computer, and Settings and Devices open", async () => {
  spawnSync("bash", [WORKER, "stop"], { stdio: "ignore" });
  await local(a, URLA);
  const box = a.getByTestId("unreachable");
  await box.getByText("The foxsync server cannot be reached.").waitFor();
  await a.getByTestId("known-profiles").getByText("Main profile").waitFor();
  need_(!(await box.getByText(/dial tcp|connection refused/).isVisible()), "the raw error is in view");
  await look(a, "no-server");
  await local(a, URLA, "/settings");
  await a.getByTestId("about").locator("summary").first().click();
  await a.getByText("The newest version cannot be checked right now.").waitFor();
  await a.getByRole("heading", { name: "Trash" }).waitFor();
  need_(!(await a.getByText(/dial tcp|connection refused/).first().isVisible()), "a raw error on Settings");
  await look(a, "no-server-settings");
  await local(a, URLA, "/devices");
  await a.getByText("This computer:").waitFor();
  return true;
});

await browser.close();
console.log(`== ${pass} passed, ${fail} failed`);
process.exit(fail ? 1 : 0);
