// The admin section at 360, 768 and 1280 px: table heads on one line, no sideways scrolling, the menu and the
// addresses. Driven by agent/scripts/e2e-adminlook.sh.
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { chromium } from "playwright";
import { pic } from "./icons.mjs";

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
  ["enrollments", "Waiting for approval", "Computers waiting for approval"],
  ["updates", "Updates", null],
  ["backup/default", "Default settings", null],
  ["audit", "Audit log", "Audit log"],
  ["invites", "Invitations", null],
  ["devices", "Computers", null],
  ["backup/profiles", "Backup profiles", null],
  ["backup/groups", "Backup groups", null],
  ["mail", "Mail", null],
  ["privacy", "Privacy", null],
  ["diagnostics", "Diagnostics", null],
];
const LISTED = ["Accounts", "Sign-up requests", "Invitations", "Admins", "Computers", "Waiting for approval", "Updates", "Installers", "Profiles", "Groups", "Default settings", "Mail", "Privacy", "Audit log", "Costs", "Problem reports", "Diagnostics"];

/** Table heads that take more than one line, words of buttons broken apart, and whether the page scrolls sideways. */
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
    // a button is as tall as its text needs: it may wrap between words, never inside one ("Refr/esh")
    const broken = [...document.querySelectorAll("button, .btn")]
      .filter((b) => b.offsetParent !== null)
      .flatMap((b) => {
        const out = [];
        const walk = document.createTreeWalker(b, NodeFilter.SHOW_TEXT);
        for (let t = walk.nextNode(); t; t = walk.nextNode()) {
          if (t.parentElement.closest(".email, .wrapany")) continue; // an address may wrap at its @ and dots
          for (const m of t.textContent.matchAll(/\S+/g)) {
            const r = document.createRange();
            r.setStart(t, m.index);
            r.setEnd(t, m.index + m[0].length);
            if (new Set([...r.getClientRects()].map((x) => Math.round(x.top))).size > 1) out.push(m[0]);
          }
        }
        return out;
      });
    // an address in a table or list breaks after "@" or "." only (the JSON details of the audit log may break anywhere)
    const chars = [];
    let block = null;
    for (const cell of document.querySelectorAll(".admin-page td, .admin-page li")) {
      const walk = document.createTreeWalker(cell, NodeFilter.SHOW_TEXT);
      for (let t = walk.nextNode(); t; t = walk.nextNode()) {
        if (t.parentElement.closest(".muted.wrapany, .rawdetail")) continue;
        const b = t.parentElement.closest("div, td, li");
        if (b !== block) chars.push({ c: " " });
        block = b;
        for (let k = 0; k < t.textContent.length; k++) {
          const r = document.createRange();
          r.setStart(t, k);
          r.setEnd(t, k + 1);
          chars.push({ c: t.textContent[k], top: r.getClientRects()[0]?.top });
        }
      }
    }
    const cut = [...chars.map((x) => x.c).join("").matchAll(/\S+@\S+/g)]
      .filter((m) => {
        const w = chars.slice(m.index, m.index + m[0].length);
        return w.some((x, k) => k > 0 && x.top - w[k - 1].top > 4 && !"@.".includes(w[k - 1].c));
      })
      .map((m) => m[0]);
    const wide = document.documentElement.scrollWidth - window.innerWidth;
    return [broken.length ? "button words broken: " + broken.join(", ") : "", cut.length ? "addresses cut inside a word: " + cut.join(", ") : "", tall.length ? "heads on two lines: " + tall.join(", ") : "", wide > 1 ? `scrolls sideways by ${wide} px` : ""].filter(Boolean).join("; ");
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
      if (width !== 768) await pic(page, { path: path.join(SHOTS, `${name}-${width}.png`), fullPage: true });
      return layout(page);
    });
  }

  await step(`${width}px: the menu`, async () => {
    await open("accounts");
    const nav = page.getByRole("navigation", { name: "Administration" });
    const pick = page.getByRole("button", { name: /^Section:/ });
    if (width < 880) {
      if (await nav.isVisible()) return "the list is shown before the button is pressed";
      if ((await pick.boundingBox()).height < 44) return "the button is lower than 44 px";
      await pick.focus();
      await page.keyboard.press("Enter");
      const names = (await nav.getByRole("link").allInnerTexts()).map((x) => x.replace(/\s*\d+$/, ""));
      if (names.join() !== LISTED.join()) return "the list has " + names.join(", ");
      // the keyboard walks the links without opening anything
      await page.keyboard.press("Tab");
      await page.keyboard.press("Tab");
      if (!(await page.evaluate(() => location.hash.endsWith("/accounts")))) return "moving the focus opened a page";
      await page.keyboard.press("Escape");
      if (await nav.isVisible()) return "Escape does not close the list";
      await pick.click();
      await nav.getByRole("link", { name: "Audit log" }).click();
    } else {
      if (await pick.isVisible()) return "the button is shown beside the list";
      const names = (await nav.getByRole("link").allInnerTexts()).map((x) => x.replace(/\s*\d+$/, ""));
      if (names.join() !== LISTED.join()) return "the list has " + names.join(", ");
      await nav.getByRole("link", { name: "Audit log" }).click();
    }
    await page.getByRole("heading", { name: "Audit log", level: 1 }).waitFor();
  });

  await step(`${width}px: the address from before (retention) opens backup/default`, async () => {
    await open("retention");
    await page.getByRole("heading", { name: "Default settings", level: 1 }).waitFor();
    await page.waitForFunction(() => location.hash === "#/admin/backup/default");
  });
  await ctx.close();
}
await browser.close();
console.log(`== ${pass} passed, ${fail} failed`);
process.exit(fail ? 1 : 0);
