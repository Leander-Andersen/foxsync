// The page of a foxsync:// link and of a start without an own copy. Driven by agent/scripts/e2e-setup.sh, one case a run.
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { chromium } from "playwright";
import { pic } from "./icons.mjs";

const E = process.env;
const need = (k) => E[k] || (console.error("missing env " + k), process.exit(2));
const URL_ = need("CONNECT_URL"), CASE = need("CONNECT_CASE"), SERVER = need("CONNECT_SERVER"), SHOTS = need("CONNECT_SHOTS");

function findChromium() {
  if (E.PLAYWRIGHT_CHROMIUM) return E.PLAYWRIGHT_CHROMIUM;
  const base = path.join(os.homedir(), ".cache", "ms-playwright");
  const dirs = fs.readdirSync(base).filter((d) => /^chromium_headless_shell-\d+$/.test(d)).sort((a, b) => parseInt(b.split("-")[1]) - parseInt(a.split("-")[1]));
  for (const d of dirs) {
    const p = path.join(base, d, "chrome-headless-shell-linux64", "chrome-headless-shell");
    if (fs.existsSync(p)) return p;
  }
}
const want = (ok, what) => {
  if (!ok) throw new Error(what);
};

const browser = await chromium.launch({ executablePath: findChromium() });
const page = await browser.newPage();
const external = [];
page.on("request", (r) => new URL(r.url()).hostname !== "127.0.0.1" && external.push(r.url()));
try {
  await page.goto(URL_);
  const box = page.getByTestId("connect-to");
  await box.waitFor({ timeout: 15000 });
  const state = await box.getAttribute("data-state");
  const text = await box.innerText();
  if (CASE === "other") {
    want(state === "other" && text.includes("other.example.org") && text.includes("Nothing was changed"), state + ": " + text);
    want((await page.getByTestId("connect-yes").count()) === 0, "a button that changes it");
  } else if (CASE === "bad") {
    want(state === "bad" && text.includes("not a foxsync link") && !text.includes("evil") && !text.includes("unlink"), state + ": " + text);
  } else if (CASE === "cancel") {
    want(state === "ask" && (await page.getByTestId("connect-host").innerText()) === "sync.example.org", state + ": " + text);
    await page.getByTestId("connect-no").click();
    await page.getByTestId("connect-end").waitFor();
    want((await page.getByTestId("connect-end").innerText()).includes("Nothing was installed"), "end");
  } else if (CASE === "install") {
    want(state === "ask" && (await page.getByTestId("connect-yes").isDisabled()), "Connect without an address: " + text);
    await page.getByTestId("connect-address").fill(SERVER);
    await page.getByTestId("connect-yes").click();
    await page.getByTestId("connect-end").waitFor({ timeout: 60000 });
    want((await page.getByTestId("connect-end").innerText()).includes("foxsync is installed"), "end");
  } else throw new Error("unknown case " + CASE);
  want(external.length === 0, "asked elsewhere: " + external.join(" "));
  console.log("  page " + CASE + ": as expected");
} catch (e) {
  console.log("  page " + CASE + ": " + String(e.message ?? e).split("\n")[0]);
  await pic(page, { path: path.join(SHOTS, CASE + ".png"), fullPage: true });
  process.exitCode = 1;
} finally {
  await browser.close();
}
