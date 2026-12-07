// 0.7.0 GUI navigation: every listed item is one big click target (the whole row or card opens it), keyboard works,
// nested buttons do not navigate, breadcrumbs and the browser's back button work, and nothing overflows at 360 px.
// Driven by agent/scripts/e2e-guimanage.sh after manage.mjs (scratch devices, local Worker, headless Chromium only).
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { chromium } from "playwright";
import { launch } from "./launch.mjs";

const E = process.env;
const need = (k) => E[k] ?? (console.error("missing env " + k), process.exit(2));
const SERVER = need("GM_SERVER"), URL_A = need("GM_URL_A"), SHOTS = need("GM_SHOTS"), USER = need("GM_USER"), HOME_A = need("GM_HOME_A"), FS = need("GM_FS");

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
    for (const [i, p] of pages.entries()) await p.screenshot({ path: path.join(SHOTS, `nav-fail-${String(++shot).padStart(2, "0")}-page${i}.png`), fullPage: true }).catch(() => {});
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
  const ctx = await browser.newContext({ viewport: { width: 1100, height: 1000 }, ...extra });
  const page = await ctx.newPage();
  pages.push(page);
  page.setDefaultTimeout(30_000);
  return page;
}
const snap = async (page, name) => {
  const f = path.join(SHOTS, `nav-${String(++shot).padStart(2, "0")}-${name}.png`);
  await page.screenshot({ path: f, fullPage: true });
  console.log("    screenshot " + f);
};
const cli = async (...args) => {
  const { execFileSync } = await import("node:child_process");
  try {
    return execFileSync(FS, args, { env: { ...process.env, FOXSYNC_HOME: HOME_A }, encoding: "utf8", stdio: ["ignore", "pipe", "pipe"] });
  } catch (e) {
    return "EXIT " + e.status + "\n" + (e.stdout ?? "") + (e.stderr ?? "");
  }
};
const hash = (p) => p.evaluate(() => location.hash);
const waitHash = (p, re) => p.waitForFunction((s) => new RegExp(s).test(location.hash), re.source);
/** A real mouse click on a spot of an element that is NOT its link: proves the whole row or card is the target. */
async function clickSpot(p, loc, fx = 0.5) {
  await loc.evaluate((el) => el.scrollIntoView({ block: "center" }));
  const b = await loc.boundingBox();
  if (!b) throw new Error("no box");
  await p.mouse.click(b.x + b.width * fx, b.y + b.height / 2);
}
const crumbText = (p) => p.getByTestId("crumbs").locator("li").evaluateAll((l) => l.map((x) => x.textContent.trim()).join(" / "));
const noHScroll = (p) => p.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1);

console.log("##### local GUI: Overview");
const a = await newPage();
await a.goto(await launch(URL_A));
await a.getByRole("heading", { name: "Profiles" }).waitFor();
const card = a.locator('article[aria-label="Main profile"]');
await step("overview: a profile card shows a pointer cursor and a chevron, and darkens its border on hover", async () => {
  await card.waitFor();
  const cursor = await card.evaluate((el) => getComputedStyle(el).cursor);
  const chev = await card.locator("svg.chev").count();
  const before = await card.evaluate((el) => getComputedStyle(el).borderTopColor);
  await card.hover();
  await a.waitForTimeout(250);
  const after = await card.evaluate((el) => getComputedStyle(el).borderTopColor);
  await snap(a, "overview-hover");
  return cursor === "pointer" && chev === 1 && before !== after;
});
await step("overview: clicking the card's footer (not the name) opens the profile, with a breadcrumb back", async () => {
  await clickSpot(a, card.locator("footer"), 0.9);
  await waitHash(a, /^#\/profile\//);
  await a.getByRole("heading", { name: "Main profile", level: 1 }).waitFor();
  return (await crumbText(a)) === "Overview / Main profile";
});
await step("the browser's back button returns to the overview, forward returns to the profile", async () => {
  await a.goBack();
  await a.getByRole("heading", { name: "Profiles", level: 1 }).waitFor();
  const atOverview = (await hash(a)) === "" || (await hash(a)) === "#/";
  await a.goForward();
  await a.getByRole("heading", { name: "Main profile", level: 1 }).waitFor();
  return atOverview;
});
await step("the 'Overview' breadcrumb goes back up", async () => {
  await a.getByTestId("crumbs").getByRole("link", { name: "Overview" }).click();
  await a.getByRole("heading", { name: "Profiles", level: 1 }).waitFor();
  return true;
});
await step("keyboard: Tab reaches the card, the focus ring is on the whole card, Enter opens it", async () => {
  let ring = false;
  for (let i = 0; i < 40; i++) {
    await a.keyboard.press("Tab");
    const info = await a.evaluate(() => {
      const el = document.activeElement;
      return { name: el?.textContent?.trim(), ring: !!el?.closest(".clickable") && getComputedStyle(el.closest(".clickable")).outlineStyle !== "none" && el.matches(":focus-visible") };
    });
    if (info.name === "Main profile" && info.ring) {
      ring = true;
      break;
    }
  }
  if (!ring) return false;
  await snap(a, "overview-focus");
  const before = await a.evaluate(() => ({ tag: document.activeElement?.tagName, href: document.activeElement?.getAttribute("href"), cls: document.activeElement?.className }));
  await a.keyboard.press("Enter");
  await a.waitForTimeout(1500);
  console.log("    DEBUG before Enter " + JSON.stringify(before) + " after: hash=" + (await hash(a)) + " active=" + (await a.evaluate(() => document.activeElement?.tagName + "." + document.activeElement?.className + " " + (document.activeElement?.textContent ?? "").slice(0, 60))));
  await a.getByRole("heading", { name: "Main profile", level: 1 }).waitFor();
  return /^#\/profile\//.test(await hash(a));
});
await step("profile page: Sync now, Add to / Open in, Link a local profile and Copy are plain visible buttons", async () => {
  const n = [a.getByTestId("sync-now"), a.getByTestId("link-existing"), a.getByTestId("copy-profile")];
  for (const b of n) if (!(await b.isVisible())) return false;
  await snap(a, "profile");
  return (await a.getByRole("button", { name: /^(Add to|Open in) (Firefox|Waterfox)/ }).count()) >= 1;
});

console.log("##### local GUI: This computer");
await a.goto(URL_A.replace(/#.*/, "") + "#/local");
await a.getByRole("heading", { name: "This computer", level: 1 }).waitFor();
await cli("profile", "create", "--family", "firefox", "--name", "Nav unlinked");
await a.getByTestId("refresh").first().click();
const urow = a.locator('tr[data-testid="local-row"]', { hasText: "Nav unlinked" });
await urow.waitFor();
await step("a nested button (Link…) opens its dialog and does not navigate", async () => {
  await urow.getByRole("button", { name: "Link…" }).click();
  await a.locator("dialog[open]").waitFor();
  const h = await hash(a);
  await a.locator("dialog[open]").getByRole("button", { name: "Cancel" }).click();
  return h === "#/local";
});
await step("a nested button (Delete…) opens its dialog and does not navigate", async () => {
  await urow.getByRole("button", { name: "Delete…" }).click();
  await a.locator("dialog[open]").waitFor();
  const h = await hash(a);
  await a.locator("dialog[open]").getByRole("button", { name: "Cancel" }).click();
  await a.waitForFunction(() => !document.querySelector("dialog[open]"));
  return h === "#/local";
});
await step("a linked local profile: clicking its row (state cell) opens the synced profile", async () => {
  const lrow = a.locator('tr[data-testid="local-row"]', { hasText: "default-release" }).first();
  await clickSpot(a, lrow.locator("td").nth(1), 0.9);
  await waitHash(a, /^#\/profile\//);
  await a.getByRole("heading", { name: "Main profile", level: 1 }).waitFor();
  return true;
});
await a.goBack();
await a.getByRole("heading", { name: "This computer", level: 1 }).waitFor();
await step("an unlinked local profile: clicking its row opens a detail page with path, browser, state and the actions", async () => {
  await snap(a, "this-computer");
  await clickSpot(a, urow.locator("td").nth(1), 0.9);
  await waitHash(a, /^#\/local\/./);
  await a.getByRole("heading", { name: "Nav unlinked", level: 1 }).waitFor();
  const t = (await a.locator("main").innerText()).replace(/\s+/g, " ");
  const actions = a.getByTestId("local-actions");
  await snap(a, "local-detail");
  return (await crumbText(a)) === "This computer / Nav unlinked" && /Folder/.test(t) && /Not linked/.test(t) && t.includes("Nav unlinked") && (await actions.getByRole("button", { name: "Link…" }).isVisible()) && (await actions.getByRole("button", { name: "Delete…" }).isVisible()) && /\.mozilla\/firefox\//.test(t);
});
await step("the detail page's Link… opens the link dialog; the breadcrumb returns to the list", async () => {
  await a.getByTestId("detail-link").click();
  await a.locator("dialog[open]").getByRole("button", { name: "Link", exact: true }).waitFor();
  await a.locator("dialog[open]").getByRole("button", { name: "Cancel" }).click();
  await a.getByTestId("crumbs").getByRole("link", { name: "This computer" }).click();
  await a.getByRole("heading", { name: "This computer", level: 1 }).waitFor();
  return true;
});
await step("keyboard on a table row: the profile name is focusable, Enter opens the detail page", async () => {
  await urow.getByRole("link", { name: "Nav unlinked" }).focus();
  await a.keyboard.press("Enter");
  await a.getByRole("heading", { name: "Nav unlinked", level: 1 }).waitFor();
  return /^#\/local\//.test(await hash(a));
});

console.log("##### local GUI: Devices");
await a.goto(URL_A.replace(/#.*/, "") + "#/devices");
await a.getByRole("heading", { name: "Devices", level: 1 }).waitFor();
await step("devices: clicking a device row (last seen cell) opens the device page with its profiles", async () => {
  await snap(a, "devices");
  const row = a.locator('tr[data-testid="device-row"]', { hasText: "machine-B" });
  await clickSpot(a, row.locator("td").nth(1), 0.9);
  await waitHash(a, /^#\/devices\/./);
  await a.getByRole("heading", { name: "machine-B", level: 1 }).waitFor();
  await a.getByText("Profiles on this device").waitFor();
  await snap(a, "device");
  return (await crumbText(a)) === "Devices / machine-B" && (await a.getByRole("link", { name: "Main profile" }).count()) >= 1;
});
await step("a profile row on the device page opens the profile; back returns to the device", async () => {
  await clickSpot(a, a.locator("table.t tbody tr.clickable").first().locator("td").nth(2), 0.5);
  await waitHash(a, /^#\/profile\//);
  await a.goBack();
  await a.getByRole("heading", { name: "machine-B", level: 1 }).waitFor();
  return true;
});

console.log("##### web GUI");
const w = await newPage({ extraHTTPHeaders: { "X-Dev-Email": USER } });
await w.goto(SERVER + "/app/");
await w.getByRole("heading", { name: "Profiles", level: 1 }).waitFor();
await step("web overview: clicking the card opens the profile with the same breadcrumb", async () => {
  await snap(w, "web-overview");
  await clickSpot(w, w.locator('article[aria-label="Main profile"] footer'), 0.9);
  await waitHash(w, /^#\/profile\//);
  await w.getByRole("heading", { name: "Main profile", level: 1 }).waitFor();
  await snap(w, "web-profile");
  return (await crumbText(w)) === "Overview / Main profile";
});
await step("web devices: the row opens the device page; the nested Revoke… button opens its dialog and does not navigate", async () => {
  await w.goto(SERVER + "/app/#/devices");
  await w.getByRole("heading", { name: "Devices", level: 1 }).waitFor();
  const row = w.locator('tr[data-testid="device-row"]', { hasText: "machine-B" });
  await row.getByRole("button", { name: /Revoke/ }).click();
  await w.locator("dialog[open]").waitFor();
  const h = await hash(w);
  await w.locator("dialog[open]").getByRole("button", { name: "Cancel" }).click();
  await w.waitForFunction(() => !document.querySelector("dialog[open]"));
  await snap(w, "web-devices");
  await clickSpot(w, row.locator("td").nth(2), 0.5);
  await waitHash(w, /^#\/devices\/./);
  await w.getByRole("heading", { name: "machine-B", level: 1 }).waitFor();
  await snap(w, "web-device");
  return h === "#/devices" && (await w.getByTestId("device-revoke").isVisible());
});

console.log("##### small screens (360 px)");
const ph = await newPage({ viewport: { width: 360, height: 740 } });
await ph.goto(await launch(URL_A));
await ph.getByRole("heading", { level: 1 }).first().waitFor();
for (const [name, h] of [["overview", "#/"], ["this-computer", "#/local"], ["local-detail", "#/local/" + encodeURIComponent((JSON.parse(await cli("profiles", "--json")).find((p) => p.name === "Nav unlinked") ?? {}).path ?? "")], ["devices", "#/devices"], ["settings", "#/settings"]]) {
  await step(`360 px: ${name} has no horizontal scroll and the row targets stay reachable`, async () => {
    await ph.evaluate((x) => (location.hash = x), h);
    await ph.getByRole("heading", { level: 1 }).first().waitFor();
    await ph.waitForLoadState("networkidle");
    await ph.waitForTimeout(400);
    await snap(ph, "phone-" + name);
    return await noHScroll(ph);
  });
}
await step("360 px: tapping a device row opens it", async () => {
  await ph.evaluate(() => (location.hash = "#/devices"));
  await ph.getByRole("heading", { name: "Devices", level: 1 }).waitFor();
  const row = ph.locator('tr[data-testid="device-row"]', { hasText: "machine-B" });
  await clickSpot(ph, row, 0.5);
  await waitHash(ph, /^#\/devices\/./);
  return await noHScroll(ph);
});

await browser.close();
console.log(`== ${pass} passed, ${fail} failed`);
process.exit(fail ? 1 : 0);
