// Getting foxsync onto a computer: the download buttons and the administrator's Installers page. Driven by
// agent/scripts/e2e-installers.sh against its own Worker; INS_PHASE is "none" (the server has none) or "all".
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { chromium } from "playwright";
import { pic } from "./icons.mjs";

const E = process.env;
const SERVER = E.INS_SERVER, SHOTS = E.INS_SHOTS, V = E.INS_VERSION, PHASE = E.INS_PHASE;
fs.mkdirSync(SHOTS, { recursive: true });
let fail = 0;
async function step(name, fn) {
  try {
    await fn();
    console.log("  PASS: " + name);
  } catch (e) {
    fail++;
    console.log("  FAIL: " + name + " -- " + String(e.message ?? e).split("\n").slice(0, 5).join(" | "));
  }
}
const must = (c, what) => {
  if (!c) throw new Error(what);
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
const browser = await chromium.launch({ executablePath: findChromium(), args: ["--no-sandbox"] });
async function open(userAgent) {
  const ctx = await browser.newContext({ viewport: { width: 1280, height: 900 }, extraHTTPHeaders: { "X-Dev-Email": "dev@localhost" }, ...(userAgent ? { userAgent } : {}) });
  const p = await ctx.newPage();
  p.setDefaultTimeout(20_000);
  return p;
}
async function look(page, name) {
  for (const [w, height] of [[360, 780], [1280, 900]]) {
    await page.setViewportSize({ width: w, height });
    await pic(page, { path: path.join(SHOTS, `${name}-${w}.png`), fullPage: true });
    const over = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
    must(over <= 1, `${name} scrolls sideways at ${w}px by ${over}`);
  }
}
// the MSI is saved under the server's name
const MSI = `foxsync-setup-${new URL(SERVER).host.replace(":", "_")}.msi`;
const WINDOWS = "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:140.0) Gecko/20100101 Firefox/140.0";

if (PHASE === "none") {
  await step("without installers the page has the Linux command and no command for Windows", async () => {
    const p = await open(WINDOWS);
    await p.goto(SERVER + "/app/#/devices");
    await p.getByTestId("cmdbox").first().waitFor();
    must(!(await p.getByTestId("install").innerText()).includes("PowerShell"), "a PowerShell line");
    must((await p.getByTestId("download").count()) === 0, "a download without installers");
  });
  await step("the administrator's page says that there are none", async () => {
    const p = await open();
    await p.goto(SERVER + "/app/#/admin/installers");
    await p.getByText("This server has no installers yet").waitFor();
  });
} else {
  await step("Windows: the installer first, what Windows may say, the connect link, no command", async () => {
    const p = await open(WINDOWS);
    await p.goto(SERVER + "/app/#/devices");
    const main = p.getByTestId("download-main");
    await main.waitFor();
    must((await main.innerText()) === "Download foxsync for Windows" && (await main.getAttribute("href")) === "/agent/setup/windows.msi", "main button");
    await p.getByTestId("publisher").getByText("your decision").waitFor();
    must((await p.getByTestId("connect-link").getAttribute("href")) === "foxsync://connect/" + new URL(SERVER).host, "connect link");
    must((await p.getByTestId("cmdbox").count()) === 0 && !(await p.getByTestId("install").innerText()).includes("terminal"), "a command for Windows");
    await p.getByText("Nothing happened?").waitFor();
    await look(p, "person-windows");
    const [dl] = await Promise.all([p.waitForEvent("download"), main.click()]);
    must(dl.suggestedFilename().startsWith("foxsync-setup-"), "file name " + dl.suggestedFilename());
    await p.getByTestId("download-other").click();
    must((await main.getAttribute("href")) === "/agent/setup/linux-amd64.deb", "the other system");
    await p.getByText("Use a terminal instead").click();
    await p.getByTestId("cmdbox").first().waitFor();
  });
  await step("Linux: the .deb first, the other processors beside it", async () => {
    const p = await open("Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0");
    await p.goto(SERVER + "/app/#/devices");
    await p.getByRole("link", { name: "Download foxsync for Linux" }).waitFor();
    await p.getByRole("link", { name: "64-bit ARM" }).waitFor();
    await look(p, "person-linux");
  });
  await step("Installers under Computers: the commands with this server's address, and the limits", async () => {
    const p = await open();
    await p.goto(SERVER + "/app/#/admin/installers");
    await p.getByRole("heading", { name: "Installers", level: 1 }).waitFor();
    await p.getByRole("navigation", { name: "Administration" }).getByRole("link", { name: "Installers" }).waitFor();
    await p.getByTestId("installers-windows").waitFor();
    const t = await p.locator("body").innerText();
    for (const want of [`msiexec /i ${MSI} /qn SERVER=${SERVER}`, `msiexec /x ${MSI} /qn`, "needs no administrator rights", "Do not run it as another account", " MB", "ServerUrl", "/etc/foxsync/server", "AppLocker", "Smart App Control", "Product code", "openssl pkeyutl -verify"])
      must(t.includes(want), "missing: " + want);
    await look(p, "admin-installers");
  });
}
await browser.close();
process.exit(fail ? 1 : 0);
