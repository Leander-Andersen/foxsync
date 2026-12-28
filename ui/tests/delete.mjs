// 0.7.0 combined delete in the browsers (DESIGN section 24), driven by agent/scripts/e2e-deletegui.sh:
// computer A's local GUI deletes a linked profile with "Also delete the synced copy from the server"; the web app opens on
// that profile with the delete dialog ready ("Requested from machine-A") but only deletes after the typed name and a click,
// shows "Undo delete"; computer B's local GUI then shows the "deleted from the server" banner with Keep / Move to trash.
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { chromium } from "playwright";
import { launch } from "./launch.mjs";
import { pic } from "./icons.mjs";

const E = process.env;
const need = (k) => E[k] ?? (console.error("missing env " + k), process.exit(2));
const SERVER = need("GM_SERVER"), URL_A = need("GM_URL_A"), URL_B = need("GM_URL_B"), SHOTS = need("GM_SHOTS"), USER = need("GM_USER");
const HOME_B = need("GM_HOME_B"), LID = need("GM_LID"), PB = need("GM_PB"), PA = need("GM_PA");

let shot = 0, pass = 0, fail = 0;
const ok = (m) => (pass++, console.log("  PASS: " + m));
const bad = (m, e) => (fail++, console.log("  FAIL: " + m + (e ? " -- " + String(e.message ?? e).split("\n").slice(0, 4).join(" | ") : "")));
const pages = [];
async function step(name, fn) {
  try {
    if ((await fn()) === false) bad(name);
    else ok(name);
  } catch (e) {
    bad(name, e);
    for (const [i, p] of pages.entries()) await p.screenshot({ path: path.join(SHOTS, `fail-${String(++shot).padStart(2, "0")}-page${i}.png`), fullPage: true }).catch(() => {});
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
const browser = await chromium.launch({ executablePath: findChromium(), args: ["--no-sandbox"] });
async function newPage(extra = {}) {
  const ctx = await browser.newContext({ viewport: { width: 1100, height: 900 }, ...extra });
  const page = await ctx.newPage();
  pages.push(page);
  page.setDefaultTimeout(30_000);
  return page;
}
const snap = async (page, name) => {
  const f = path.join(SHOTS, `${String(++shot).padStart(2, "0")}-${name}.png`);
  await pic(page, { path: f, fullPage: true });
  console.log("    screenshot " + f);
};
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const serverState = async (page) => {
  const r = await page.request.get(SERVER + "/app/api/profiles", { headers: { "X-Dev-Email": USER } });
  const p = (await r.json()).profiles.find((x) => x.id === LID);
  return p;
};
const WEBURL = `${SERVER}/app/#/profile/${LID}?delete=1&from=machine-A`;

console.log("##### computer A, local GUI: delete with 'Also delete the synced copy'");
const a = await newPage();
let popupUrl = "";
a.context().on("page", (p) => { popupUrl = p.url(); });
await a.goto(await launch(URL_A));
await a.getByRole("heading", { name: "Profiles" }).waitFor();
await a.evaluate(() => (location.hash = "#/local"));
await a.getByRole("heading", { name: "This computer" }).waitFor();
await step("the delete dialog of a linked profile has the unticked checkbox 'Also delete the synced copy from the server'", async () => {
  const row = a.locator("tr", { hasText: "default-release" });
  await row.getByRole("button", { name: "Delete…" }).click();
  const box = a.getByTestId("also-server").locator("input");
  await a.getByText("Also delete the synced copy from the server").waitFor();
  const unticked = !(await box.isChecked());
  await snap(a, "a1-delete-dialog-unticked");
  return unticked;
});
await step("ticking it explains that the web app asks for the confirmation; the typed local name is still needed", async () => {
  await a.getByTestId("also-server").locator("input").check();
  const btn = a.getByRole("button", { name: "Move to trash and remove" });
  const before = await btn.isDisabled();
  await a.getByLabel(/Type/).fill("default-release");
  await a.getByText(/you confirm with your own login/).waitFor();
  await snap(a, "a2-delete-dialog-ticked");
  return before && !(await btn.isDisabled());
});
await step("confirming moves the local profile to the trash at once; the server still has the synced profile", async () => {
  await a.getByRole("button", { name: "Move to trash and remove" }).click();
  await a.waitForFunction(() => document.querySelector("dialog[open]") === null);
  await sleep(1500);
  const w = await newPage({ extraHTTPHeaders: { "X-Dev-Email": USER } });
  const st = await serverState(w);
  await snap(a, "a3-after-delete");
  return !fs.existsSync(PA) && st && st.deleted_at === null;
});
await step("the GUI offered the web app address (opened as a new tab as no desktop browser could be started)", async () => {
  for (let i = 0; i < 20 && !popupUrl; i++) await sleep(250);
  return popupUrl.startsWith(`${SERVER}/app/`) && popupUrl.includes(LID) && popupUrl.includes("delete=1") && popupUrl.includes("from=machine-A");
});

const holdDown = async (page, name) => {
  await page.getByRole("button", { name }).hover();
  await page.mouse.down();
  await page.waitForTimeout(3300);
  await page.mouse.up();
};

console.log("##### web app: the delete page, prefilled, confirmed with the owner's login");
const w = await newPage({ extraHTTPHeaders: { "X-Dev-Email": USER } });
await w.goto(WEBURL);
await step("the web app opens on the profile with the delete dialog ready and 'Requested from machine-A'", async () => {
  await w.getByText("Requested from machine-A").waitFor();
  await w.getByRole("button", { name: "Delete profile" }).waitFor();
  await snap(w, "w1-delete-prefilled");
  return true;
});
await step("nothing is deleted yet, and one click does not do it: the button has to be held", async () => {
  await w.getByRole("button", { name: "Delete profile" }).click();
  await sleep(500);
  const st = await serverState(w);
  return (await w.getByRole("dialog").count()) === 1 && st.deleted_at === null;
});
await step("cancelling leaves the profile alone and clears the request from the address", async () => {
  await w.getByRole("button", { name: "Cancel" }).click();
  await w.waitForFunction(() => !location.hash.includes("delete=1"));
  const st = await serverState(w);
  await snap(w, "w2-cancelled");
  return st.deleted_at === null;
});
await step("opening the address again and holding the button deletes it; the page offers Undo delete", async () => {
  await w.goto(WEBURL + "&x=1");
  await w.getByText("Requested from machine-A").waitFor();
  await snap(w, "w3-hold");
  await holdDown(w, "Delete profile");
  await w.getByTestId("deleted-state").waitFor();
  await snap(w, "w4-deleted-undo");
  const st = await serverState(w);
  return st.deleted_at > 0 && (await w.getByTestId("undo-delete").isVisible());
});
await step("Undo delete brings the profile back", async () => {
  await w.getByTestId("undo-delete").click();
  await w.getByRole("heading", { level: 1, name: "Main profile" }).waitFor();
  const st = await serverState(w);
  await snap(w, "w5-undone");
  return st.deleted_at === null;
});
await step("deleting it again (the other computers will notice)", async () => {
  await w.goto(WEBURL + "&x=2");
  await holdDown(w, "Delete profile");
  await w.getByTestId("deleted-state").waitFor();
  return (await serverState(w)).deleted_at > 0;
});

console.log("##### computer B, local GUI: the notice");
const b = await newPage();
await b.goto(await launch(URL_B));
await step("B shows 'was deleted from the server on <date>' with the unlinked-and-kept text and both buttons", async () => {
  await b.getByTestId("deleted-notice").waitFor({ timeout: 100_000 }); // the GUI re-reads the server list every 30 s
  const t = await b.getByTestId("deleted-notices").innerText();
  await snap(b, "b1-notice");
  return /"Main profile" was deleted from the server on \d{1,2} \w{3} \d{4}/.test(t) && /is no longer synced and was kept/.test(t) && (await b.getByTestId("notice-keep").isVisible()) && (await b.getByTestId("notice-trash").isVisible());
});
await step("the profile on B is untouched", async () => fs.existsSync(path.join(PB, "prefs.js")));
await step("Move to trash asks first, then moves the folder to foxsync's trash and the banner goes", async () => {
  await b.getByTestId("notice-trash").click();
  await b.getByText("Folder:").first().waitFor();
  await snap(b, "b2-trash-dialog");
  await b.getByRole("dialog").getByRole("button", { name: "Move to trash" }).hover();
  await b.mouse.down();
  await sleep(3300);
  await b.mouse.up();
  await b.waitForFunction(() => document.querySelector('[data-testid="deleted-notice"]') === null);
  const trash = path.join(HOME_B, ".local/share/foxsync/trash");
  return !fs.existsSync(PB) && fs.readdirSync(trash).some((d) => d.endsWith(path.basename(PB)));
});

await browser.close();
console.log(`== ${pass} passed, ${fail} failed`);
process.exit(fail ? 1 : 0);
