// The admin section at 360, 768 and 1280 px: table heads on one line, no sideways scrolling, the menu and the
// addresses. Driven by agent/scripts/e2e-adminlook.sh.
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { chromium } from "playwright";

const E = process.env;
const need = (k) => E[k] ?? (console.error("missing env " + k), process.exit(2));
const SERVER = need("AL_SERVER"), SHOTS = need("AL_SHOTS");
let pass = 0, fail = 0;
const ok = (m) => (pass++, console.log("  PASS: " + m));
const bad = (m, e) => (fail++, console.log("  FAIL: " + m + (e ? " -- " + String(e.message ?? e).split("\n").slice(0, 3).join(" | ") : "")));
async function step(name, fn) {
  try {
    const why = await fn();
    if (why) bad(name, why);
    else ok(name);
  } catch (e) {
    bad(name, e);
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
const accounts = (await (await fetch(SERVER + "/app/api/admin/accounts")).json()).accounts;
const account = accounts.find((a) => a.device_count > 0).id;
// [address, heading, table that must be there]
const PAGES = [
  ["accounts", "Accounts", "Accounts"],
  ["accounts/" + account, null, null],
  ["signups", "Sign-up requests", "Sign-up requests"],
  ["admins", "Admins", "Admins"],
  ["enrollments", "Pending codes", "Pending codes"],
  ["updates", "Updates", null],
  ["backup/default", "Backup retention", null],
  ["audit", "Audit log", "Audit log"],
  ["invites", "Invitations", null],
  ["devices", "Devices", null],
  ["backup/profiles", "Backup profiles", null],
  ["backup/groups", "Backup groups", null],
  ["mail", "Mail", null],
];
const LISTED = ["Accounts", "Sign-up requests", "Admins", "Pending codes", "Updates", "Default settings", "Audit log"];

/** Table heads that take more than one line, and whether the page scrolls sideways. */
const layout = (page) =>
  page.evaluate(() => {
    const tall = [...document.querySelectorAll("th")]
      .filter((th) => th.offsetParent !== null && th.textContent.trim() !== "")
      .filter((th) => {
        const r = document.createRange();
        r.selectNodeContents(th);
        return new Set([...r.getClientRects()].map((x) => Math.round(x.top))).size > 1;
      })
      .map((th) => th.textContent.trim());
    const wide = document.documentElement.scrollWidth - window.innerWidth;
    return [tall.length ? "heads on two lines: " + tall.join(", ") : "", wide > 1 ? `scrolls sideways by ${wide} px` : ""].filter(Boolean).join("; ");
  });

const browser = await chromium.launch({ executablePath: findChromium(), args: ["--no-sandbox"] });
for (const width of [360, 768, 1280]) {
  const ctx = await browser.newContext({ viewport: { width, height: 900 } });
  const page = await ctx.newPage();
  page.setDefaultTimeout(20_000);
  const open = async (hash) => {
    await page.goto(SERVER + "/app/#/admin/" + hash);
    await page.locator(".admin-page h1").first().waitFor();
    await page.waitForLoadState("networkidle");
    await page.waitForFunction(() => !document.querySelector(".admin-page .loading")); // the data, not the wait for it
  };
  for (const [hash, heading, table] of PAGES) {
    const name = hash.startsWith("accounts/") ? "account" : hash.replace("/", "-");
    await step(`${width}px ${name}`, async () => {
      await open(hash);
      if (heading) await page.getByRole("heading", { name: heading, level: 1 }).waitFor();
      if (table) await page.getByRole("table", { name: table }).waitFor();
      if (width !== 768) await page.screenshot({ path: path.join(SHOTS, `${name}-${width}.png`), fullPage: true });
      return layout(page);
    });
  }

  await step(`${width}px: the menu`, async () => {
    await open("accounts");
    const nav = page.getByRole("navigation", { name: "Administration" });
    const pick = page.getByRole("combobox", { name: "Section" });
    if (width < 880) {
      if (await nav.isVisible()) return "the list is shown beside the select";
      const names = await pick.locator("option").allInnerTexts();
      if (names.join() !== LISTED.join()) return "the select lists " + names.join(", ");
      if ((await pick.boundingBox()).height < 44) return "the select is lower than 44 px";
      await pick.selectOption("audit");
    } else {
      if (await pick.isVisible()) return "the select is shown beside the list";
      const names = await nav.getByRole("link").allInnerTexts();
      if (names.join() !== LISTED.join()) return "the list has " + names.join(", ");
      await nav.getByRole("link", { name: "Audit log" }).click();
    }
    await page.getByRole("heading", { name: "Audit log", level: 1 }).waitFor();
  });

  await step(`${width}px: the address from before (retention) opens backup/default`, async () => {
    await open("retention");
    await page.getByRole("heading", { name: "Backup retention", level: 1 }).waitFor();
    await page.waitForFunction(() => location.hash === "#/admin/backup/default");
  });
  await ctx.close();
}
await browser.close();
console.log(`== ${pass} passed, ${fail} failed`);
process.exit(fail ? 1 : 0);
