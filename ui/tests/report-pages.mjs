// Browser test of "Report a problem" (design section 122). Driven by agent/scripts/e2e-report.sh.
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { chromium } from "playwright";
import { pic } from "./icons.mjs";
import { launch } from "./launch.mjs";

const E = process.env;
const need = (k) => E[k] ?? (console.error("missing env " + k), process.exit(2));
const LOCAL = need("GUI_LOCAL_URL"), REMOTE = need("GUI_REMOTE_URL"), SHOTS = need("GUI_SHOTS");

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
function findChromium() {
  if (E.PLAYWRIGHT_CHROMIUM) return E.PLAYWRIGHT_CHROMIUM;
  const base = path.join(os.homedir(), ".cache", "ms-playwright");
  const d = fs.readdirSync(base).filter((x) => /^chromium_headless_shell-\d+$/.test(x)).sort((a, b) => parseInt(b.split("-")[1]) - parseInt(a.split("-")[1]))[0];
  return path.join(base, d, "chrome-headless-shell-linux64", "chrome-headless-shell");
}
const browser = await chromium.launch({ executablePath: findChromium() });
const errors = [];
async function open(url, opts = {}) {
  const p = await (await browser.newContext({ viewport: { width: 1280, height: 800 }, acceptDownloads: true, ...opts })).newPage();
  p.on("pageerror", (e) => errors.push(String(e)));
  p.on("console", (m) => /Content Security Policy/.test(m.text()) && errors.push(m.text()));
  await p.goto(url);
  return p;
}
const go = (p, hash) => p.evaluate((h) => (location.hash = h), hash);
/** light, dark and a phone's width; nothing may stick out of the phone */
async function pictures(p, name) {
  for (const [suffix, scheme, width] of [["light", "light", 1280], ["dark", "dark", 1280], ["phone", "light", 390]]) {
    await p.emulateMedia({ colorScheme: scheme });
    await p.setViewportSize({ width, height: 800 });
    const over = await p.evaluate(() => Math.max(document.documentElement.scrollWidth - window.innerWidth, ...[...document.querySelectorAll("dialog[open]")].map((d) => d.scrollWidth - d.clientWidth)));
    if (over > 0) throw new Error(`${name}: wider than ${width} by ${over}`);
    await pic(p, { path: path.join(SHOTS, `${name}-${suffix}.png`), fullPage: true });
  }
  await p.emulateMedia({ colorScheme: "light" });
  await p.setViewportSize({ width: 1280, height: 800 });
}
const dialog = (p) => p.getByRole("dialog", { name: "Report a problem" });
const numberIn = async (p) => /Report ([A-Z2-9]{4}) is sent/.exec(await p.getByTestId("report-done").innerText())[1];
const close = (p) => dialog(p).getByRole("button", { name: "Close" }).click();
const admin = () => open(REMOTE + "#/admin/reports", { extraHTTPHeaders: { "X-Dev-Email": "dev@localhost" } });

if (E.GUI_PHASE === "down") {
  const p = await open(await launch(LOCAL));
  await step("a report that waits is offered, and an error offers a report with its text", async () => {
    await go(p, "#/devices");
    const beside = p.getByTestId("report-this").first();
    await beside.waitFor({ timeout: 30000 });
    await beside.click();
    await dialog(p).getByTestId("report-error").waitFor();
    await dialog(p).getByText("A report is waiting to be sent").waitFor();
  });
  await step("the server is away: the window says so and offers a file and later", async () => {
    await dialog(p).getByTestId("report-send").click();
    await dialog(p).getByTestId("report-failed").waitFor({ timeout: 40000 });
    await dialog(p).getByTestId("report-later").waitFor();
    const down = p.waitForEvent("download");
    await dialog(p).getByTestId("report-save").click();
    const file = await down;
    const doc = JSON.parse(fs.readFileSync(await file.path(), "utf8"));
    if (!doc.error_shown?.text) throw new Error("the error is not in the file");
    await pictures(p, "down");
  });
  await browser.close();
  process.exit(fail ? 1 : 0);
}

const p = await open(await launch(LOCAL));
await step("two clicks from the menu send a report", async () => {
  await p.getByTestId("report-menu").click();
  await dialog(p).getByTestId("report-send").click();
  const n = await numberIn(p);
  await pictures(p, "sent");
  await close(p);
  return !!n;
});
let shown = "", sentNumber = "";
await step("See what is sent shows the bytes that go out", async () => {
  await p.getByTestId("report-menu").click();
  await dialog(p).locator("textarea").fill('My <img src=x onerror="document.title=1"> bookmarks are gone');
  await dialog(p).getByLabel("Within the last hour").check();
  await dialog(p).getByRole("combobox").selectOption("Firefox");
  await dialog(p).getByTestId("report-preview").click();
  shown = await dialog(p).getByTestId("report-text").innerText();
  if (!shown.includes("Main profile") || !shown.includes("machine-A")) throw new Error("names missing");
  await pictures(p, "window");
  await dialog(p).getByTestId("report-omit").check();
  await dialog(p).getByTestId("report-text").waitFor({ state: "detached" });
  await dialog(p).getByTestId("report-preview").click();
  shown = await dialog(p).getByTestId("report-text").innerText();
  if (shown.includes("Main profile") || shown.includes("machine-A")) throw new Error("names not left out");
  await dialog(p).getByTestId("report-send").click();
  sentNumber = await numberIn(p);
  await close(p);
});
await step("Settings and the tray's address open the window", async () => {
  await go(p, "#/settings");
  await p.getByTestId("report-settings").click();
  await dialog(p).getByRole("button", { name: "Cancel" }).click();
  await go(p, "#/report");
  await dialog(p).getByTestId("report-send").waitFor();
  await dialog(p).getByRole("button", { name: "Cancel" }).click();
});
await step("Account lists one's own reports", async () => {
  await go(p, "#/account");
  const list = p.getByTestId("my-reports");
  await list.getByText(sentNumber).waitFor();
  await list.scrollIntoViewIfNeeded();
  await pictures(p, "account");
});

const a = await admin();
await step("Admin lists the reports and counts the open ones", async () => {
  await a.getByRole("link", { name: sentNumber }).waitFor();
  await a.locator('.admin-nav a[href="#/admin/reports"] .badge').waitFor();
  await pictures(a, "admin-list");
});
await step("one report: exactly what was sent, readable, as text only; download, done", async () => {
  await a.getByRole("link", { name: sentNumber }).click();
  await a.getByText("bookmarks are gone").first().waitFor();
  if ((await a.locator("main img").count()) !== 0 || (await a.title()) === "1") throw new Error("markup ran");
  const down = a.waitForEvent("download");
  await a.getByRole("button", { name: "Download" }).click();
  const got = fs.readFileSync(await (await down).path(), "utf8");
  if (got.trim() !== shown.trim()) throw new Error("not the bytes that were shown");
  await pictures(a, "admin-one");
  await a.getByRole("button", { name: "Mark as done" }).click();
  await a.getByRole("button", { name: "Open it again" }).waitFor();
});
await step("deleted by holding", async () => {
  const hold = a.getByRole("button", { name: "Hold to delete" });
  await hold.hover();
  await a.mouse.down();
  await a.waitForTimeout(3600);
  await a.mouse.up();
  await a.waitForURL(/#\/admin\/reports$/);
  await a.getByRole("table", { name: "Problem reports" }).waitFor();
  return (await a.getByRole("link", { name: sentNumber }).count()) === 0;
});
await step("no page errors", async () => {
  if (errors.length) throw new Error(errors.join(" / "));
});
await browser.close();
process.exit(fail ? 1 : 0);
