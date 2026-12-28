// Browser test of Repair and Remove with the Linux package (DESIGN section 114), driven by
// agent/scripts/e2e-debrepair.sh: the page is served by the package's program, with FOXSYNC_HOME in scratch.
import { execFileSync, spawn } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { chromium } from "playwright";

const E = process.env;
const need = (k) => E[k] ?? (console.error("missing env " + k), process.exit(2));
const STARTER = need("DEB_STARTER"), FS = need("DEB_FS"), HOME = need("DEB_HOME"), NEW = need("DEB_NEW"), SERVER = need("DEB_SERVER"), SHOTS = need("DEB_SHOTS");
const OWN = path.join(HOME, ".local/bin/foxsync");

let fail = 0;
async function step(name, fn) {
  try {
    if ((await fn()) === false) throw new Error("not true");
    console.log("  PASS: " + name);
  } catch (e) {
    fail++;
    console.log("  FAIL: " + name + " -- " + String(e.message ?? e).split("\n").slice(0, 4).join(" | "));
  }
}
const servers = [];
// the starter's own page server, as `foxsync repair --window` and the menu entry start it
async function serve(home) {
  const child = spawn(STARTER, ["ui", "--no-open"], { env: { ...process.env, FOXSYNC_HOME: home, FOXSYNC_HANDOVER: "1" }, stdio: ["ignore", "pipe", "inherit"] });
  servers.push(child);
  return new Promise((done, no) => {
    let out = "";
    child.stdout.on("data", (d) => {
      const m = (out += d).match(/http:\/\/127\.0\.0\.1:\d+\/#c=[0-9a-f]+/);
      if (m) done(m[0]);
    });
    setTimeout(() => no(new Error("no address")), 20_000);
  });
}
function findChromium() {
  if (E.PLAYWRIGHT_CHROMIUM) return E.PLAYWRIGHT_CHROMIUM;
  const base = path.join(os.homedir(), ".cache", "ms-playwright");
  const d = fs.readdirSync(base).filter((x) => /^chromium_headless_shell-\d+$/.test(x)).sort((a, b) => parseInt(b.split("-")[1]) - parseInt(a.split("-")[1]))[0];
  return path.join(base, d, "chrome-headless-shell-linux64", "chrome-headless-shell");
}
const browser = await chromium.launch({ executablePath: findChromium() });
const errors = [];
async function open(url, route) {
  const p = await (await browser.newContext({ viewport: { width: 1100, height: 900 } })).newPage();
  p.on("pageerror", (e) => errors.push(String(e)));
  await p.goto(url + "&go=" + route);
  return p;
}
async function shot(p, name) {
  for (const scheme of ["light", "dark"]) {
    await p.emulateMedia({ colorScheme: scheme });
    await p.waitForTimeout(600); // colours fade in
    await p.screenshot({ path: path.join(SHOTS, `${name}-${scheme}.png`), fullPage: true });
  }
}

// a person who has just installed the package and opens foxsync from the menu
let p = await open(await serve(NEW), "/connect-to");
await step("first start: the page offers the install for this person", async () => {
  await p.getByTestId("connect-to").waitFor();
  await p.getByTestId("connect-address").fill("sync.example.org");
  await shot(p, "1-first-start");
  const main = p.locator("[data-testid=connect-to] button.primary");
  if ((await main.count()) !== 1 || (await main.innerText()).trim() !== "Install") throw new Error("the main button is not Install");
  if ((await p.getByTestId("connect-no").count()) !== 0) throw new Error("Cancel on a first start");
});

fs.rmSync(OWN);
p = await open(await serve(HOME), "/repair");
await step("Repair and Remove are offered although the program is gone", async () => {
  await p.getByTestId("computer-repair").waitFor();
  await shot(p, "2-repair");
  return (await p.getByTestId("uninstall").count()) === 0; // nothing installed: nothing to remove
});
await step("Repair from the page fetches it again and says each point", async () => {
  await p.getByTestId("computer-repair").click();
  await p.getByTestId("computer-done").waitFor({ timeout: 90_000 });
  await shot(p, "3-repaired");
  const n = await p.getByTestId("repair-point").count();
  return n === 5 && fs.readFileSync(OWN).equals(fs.readFileSync(FS)) && (await p.locator('[data-testid="repair-point"][data-result="failed"]').count()) === 0;
});
await step("then Remove is there, and holding its button removes the person's foxsync", async () => {
  const hold = p.getByRole("button", { name: "Uninstall foxsync" });
  await hold.waitFor();
  await shot(p, "4-remove");
  const b = await hold.boundingBox();
  await p.mouse.move(b.x + b.width / 2, b.y + b.height / 2);
  await p.mouse.down();
  await p.getByTestId("uninstalled").waitFor({ timeout: 90_000 });
  await p.mouse.up();
  await shot(p, "5-removed");
  return !fs.existsSync(OWN) && fs.existsSync(STARTER) && (await p.getByText("Remove it in your software centre").count()) === 1;
});

await step("Settings of the person's own foxsync: the Repair button says each point", async () => {
  fs.mkdirSync(path.dirname(OWN), { recursive: true });
  fs.copyFileSync(FS, OWN);
  fs.chmodSync(OWN, 0o755);
  const env = { ...process.env, FOXSYNC_HOME: HOME };
  try {
    execFileSync(OWN, ["repair"], { env, timeout: 90_000 });
  } catch (e) {
    console.log(String(e.stdout) + String(e.stderr));
  }
  const child = spawn(OWN, ["ui", "--no-open"], { env, stdio: ["ignore", "pipe", "inherit"] });
  servers.push(child);
  const url = await new Promise((done) => child.stdout.on("data", (d) => String(d).match(/http:\S+/) && done(String(d).match(/http:\S+/)[0])));
  p = await open(url, "/settings");
  await p.getByRole("region", { name: "Repair foxsync" }).getByTestId("repair").click({ timeout: 30_000 });
  await p.getByTestId("repair-points").waitFor({ timeout: 90_000 });
  await shot(p, "6-settings");
  // switched off by the person (the removal before did): said by the card, no red banner, no red toast
  const repair = p.getByRole("region", { name: "Repair foxsync" });
  const all = await p.locator("body").innerText();
  if (!all.includes("You turned background sync off")) throw new Error("the card does not say it");
  if ((await repair.locator(".banner").count()) !== 0 || all.includes("Turn it on under Settings")) throw new Error("said a second time: " + (await repair.innerText()));
  if (!all.includes("Repair is done.") || all.includes("Something still needs you")) throw new Error("toast");
  const cli = execFileSync(OWN, ["repair"], { env, encoding: "utf8", timeout: 90_000 });
  if (!cli.includes("Repair is done.") || !cli.includes("Background sync is turned off") || cli.includes("BROKEN")) throw new Error(cli);
  return (await p.getByTestId("repair-point").count()) === 5;
});
await step("a repair with a point that failed names it in the toast", async () => {
  await p.route("**/local-api/jobs/*", async (route) => {
    const res = await route.fetch();
    const j = await res.json();
    const point = j.result?.points?.find((x) => x.name === "Command");
    if (point) point.result = "failed";
    await route.fulfill({ response: res, json: j });
  });
  await p.getByRole("region", { name: "Repair foxsync" }).getByTestId("repair").click();
  await p.getByText("Repair is done. Not put right: Command.").waitFor({ timeout: 90_000 });
});
await step("no page errors", async () => errors.length === 0 || Promise.reject(new Error(errors.join(" ; "))));
await browser.close();
for (const s of servers) s.kill();
process.exit(fail ? 1 : 0);
