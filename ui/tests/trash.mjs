// 0.10.0 Trash section of the local GUI: listing (name, browser, size), Restore (re-linked synced profile), Delete
// permanently and Empty trash with the in-page confirmation (never a browser dialog), and the section hiding when the
// trash is empty. Driven by agent/scripts/e2e-trash.sh (scratch device, fake profile folders only).
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { chromium } from "playwright";
import { launch } from "./launch.mjs";
import { pic } from "./icons.mjs";

const E = process.env;
const need = (k) => E[k] ?? (console.error("missing env " + k), process.exit(2));
const URL_A = need("GM_URL_A"), SHOTS = need("GM_SHOTS"), TRASH = need("GM_TRASH");

let pass = 0, fail = 0, shot = 0;
const ok = (m) => (pass++, console.log("  PASS: " + m));
const bad = (m, e) => (fail++, console.log("  FAIL: " + m + (e ? " -- " + String(e.message ?? e).split("\n").slice(0, 4).join(" | ") : "")));
let page;
async function step(name, fn) {
  try {
    if ((await fn()) === false) bad(name);
    else ok(name);
  } catch (e) {
    bad(name, e);
    await page?.screenshot({ path: path.join(SHOTS, `fail-${String(++shot).padStart(2, "0")}.png`), fullPage: true }).catch(() => {});
  }
}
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
const snap = (name) => pic(page, { path: path.join(SHOTS, `${String(++shot).padStart(2, "0")}-${name}.png`), fullPage: true });
const entries = () => fs.readdirSync(TRASH).filter((n) => !n.endsWith(".foxsync.json"));

const browser = await chromium.launch({ executablePath: findChromium(), args: ["--no-sandbox"] });
const ctx = await browser.newContext({ viewport: { width: 1100, height: 1000 } });
page = await ctx.newPage();
page.setDefaultTimeout(30_000);
let nativeDialogs = 0;
page.on("dialog", (d) => (nativeDialogs++, d.dismiss()));

console.log("##### Trash section");
await page.goto(await launch(URL_A));
try {
  await page.getByRole("link", { name: "This computer" }).first().click({ timeout: 8000 });
} catch (e) {
  console.log("PAGE: " + page.url() + " :: " + (await page.locator("body").innerText()).slice(0, 600));
  throw e;
}
await page.getByRole("heading", { name: "This computer" }).waitFor();

await step("the Trash section lists the three trashed folders with browser and size", async () => {
  const t = page.getByTestId("trash");
  await t.waitFor();
  await snap("trash-list");
  const rows = await t.locator("tbody tr").count();
  const txt = await t.innerText();
  return rows === 3 && /Firefox/.test(txt) && /\d+(\.\d)? (B|KB)/.test(txt) && /Was synced with/.test(txt);
});

await step("Delete permanently opens an in-page dialog; Cancel keeps the folder", async () => {
  const before = entries().length;
  await page.getByTestId("trash").locator("tbody tr").first().getByTestId("purge-trash").click();
  await page.getByRole("dialog", { name: "Delete permanently?" }).waitFor();
  await snap("trash-purge-dialog");
  await page.getByRole("button", { name: "Cancel" }).click();
  await page.getByRole("dialog").waitFor({ state: "hidden" });
  return entries().length === before;
});

await step("confirming Delete permanently removes that folder from the trash directory", async () => {
  const row = page.getByTestId("trash").locator('tbody tr:has-text("Gone soon")');
  await row.getByTestId("purge-trash").click();
  await page.getByRole("dialog", { name: "Delete permanently?" }).getByRole("button", { name: "Delete permanently" }).click();
  await row.waitFor({ state: "detached" });
  return entries().length === 2 && !entries().some((n) => n.includes("Gone soon"));
});

await step("Restore brings the synced profile back and links it again", async () => {
  const row = page.getByTestId("trash").locator('tbody tr:has-text("Main profile")').or(page.getByTestId("trash").locator("tbody tr:has-text('abc123')"));
  await row.first().getByTestId("restore-trash").click();
  await page.getByText(/was restored and synced with Main profile again/).waitFor();
  await snap("trash-restored");
  return entries().length === 1;
});

await step("Empty trash asks in the page, then the section disappears", async () => {
  await page.getByTestId("empty-trash").click();
  const dlg = page.getByRole("dialog", { name: "Empty the trash?" });
  await dlg.waitFor();
  await snap("trash-empty-dialog");
  await dlg.getByRole("button", { name: "Empty trash" }).click();
  await page.getByTestId("trash").waitFor({ state: "detached" });
  return entries().length === 0;
});

await step("no browser alert/confirm dialog was ever shown", async () => nativeDialogs === 0);

await browser.close();
console.log(`== ${pass} passed, ${fail} failed`);
process.exit(fail ? 1 : 0);
