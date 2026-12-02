// First-run walkthrough end-to-end. Driven by agent/scripts/e2e-wizard.sh (scratch devices, own Worker).
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { chromium } from "playwright";

const E = process.env;
const need = (k) => E[k] ?? (console.error("missing env " + k), process.exit(2));
const SERVER = need("WIZ_SERVER"), URL1 = need("WIZ_URL1"), URL2 = need("WIZ_URL2"), SHOTS = need("WIZ_SHOTS"), USER = need("WIZ_USER");
const HOME2 = need("WIZ_HOME2");

let shot = 0;
let pass = 0, fail = 0;
const ok = (m) => (pass++, console.log("  PASS: " + m));
const bad = (m, e) => (fail++, console.log("  FAIL: " + m + (e ? " -- " + String(e.message ?? e).split("\n").slice(0, 4).join(" | ") : "")));
async function step(name, fn) {
  try {
    if ((await fn()) === false) bad(name);
    else ok(name);
  } catch (e) {
    bad(name, e);
    for (const [i, p] of (globalThis.allPages ?? []).entries()) await p.screenshot({ path: path.join(SHOTS, `fail-${String(++shot).padStart(2, "0")}-page${i}.png`), fullPage: true }).catch(() => {});
  }
}
const api = async (p, init = {}) => (await fetch(SERVER + p, { ...init, headers: { "X-Dev-Email": USER, "Content-Type": "application/json", Origin: SERVER } })).json();
const approve = async (code) => (await fetch(SERVER + "/app/api/enrollments/approve", { method: "POST", headers: { "X-Dev-Email": USER, "Content-Type": "application/json", Origin: SERVER }, body: JSON.stringify({ user_code: code }) })).status;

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
const ctxs = [];
async function newPage(extra = {}) {
  const ctx = await browser.newContext({ viewport: { width: 1100, height: 900 }, permissions: ["clipboard-read", "clipboard-write"], ...extra });
  ctxs.push(ctx);
  const page = await ctx.newPage();
  (globalThis.allPages ??= []).push(page);
  page.setDefaultTimeout(30_000);
  page.errors = [];
  page.on("pageerror", (e) => page.errors.push(String(e)));
  return page;
}
const snap = async (page, name) => {
  const f = path.join(SHOTS, `${String(++shot).padStart(2, "0")}-${name}.png`);
  await page.screenshot({ path: f, fullPage: true });
  console.log("    screenshot " + f);
};
const body = (page) => page.locator("body").innerText();

console.log("##### device 1: the first device of the account");
const p1 = await newPage();
await p1.goto(URL1);
await step("the walkthrough is shown on a fresh device, and the approve code with its link", async () => {
  await p1.getByRole("heading", { name: "Set up foxsync" }).waitFor();
  await p1.getByTestId("approve-code").waitFor();
  const code = (await p1.getByTestId("approve-code").innerText()).trim();
  const href = await p1.getByTestId("approve-link").getAttribute("href");
  await snap(p1, "d1-1-approve-code");
  p1.code = code;
  return /^[A-Z0-9]{4}-[A-Z0-9]{4}$/.test(code) && href === `${SERVER}/app/#/enroll?code=${code}`;
});
await step("clicking the link opens the web approval page with the code filled in; Approve completes the enrollment", async () => {
  const web = await newPage({ extraHTTPHeaders: { "X-Dev-Email": USER } });
  const [pop] = await Promise.all([p1.context().waitForEvent("page"), p1.getByTestId("approve-link").click()]);
  await pop.setViewportSize({ width: 1000, height: 700 });
  // the popup is in the wizard's context (no dev identity header): open the same URL in the signed-in context
  const href = pop.url();
  await pop.close();
  await web.goto(href);
  await web.getByRole("button", { name: "Approve", exact: true }).waitFor();
  await snap(web, "d1-2-web-approval-page");
  await web.getByRole("button", { name: "Approve", exact: true }).click();
  await web.getByText("can now finish enrolling").waitFor();
  return true;
});
let recovery = "";
await step("first device: the recovery key is shown, Continue needs the confirmation", async () => {
  await p1.getByTestId("recovery-key").waitFor();
  recovery = (await p1.getByTestId("recovery-key").innerText()).trim();
  await snap(p1, "d1-3-recovery-key");
  const btn = p1.getByRole("button", { name: /I've saved it/ });
  if (!(await btn.isDisabled())) throw new Error("Continue was enabled before the confirmation");
  return /^fsrk1[a-z0-9-]{20,}$/.test(recovery) || (console.log("    key looks like: " + recovery.slice(0, 12) + "..." + recovery.length), false);
});
await step("copy puts the key on the clipboard", async () => {
  await p1.getByRole("button", { name: "Copy", exact: true }).click();
  return (await p1.evaluate(() => navigator.clipboard.readText())) === recovery;
});
await step("reloading the page keeps showing the same recovery key (not lost before it is confirmed)", async () => {
  await p1.reload();
  await p1.getByTestId("recovery-key").waitFor();
  return (await p1.getByTestId("recovery-key").innerText()).trim() === recovery;
});
await step("confirm and continue to the profile list", async () => {
  await p1.getByLabel("I have saved my recovery key somewhere safe").check();
  await p1.getByRole("button", { name: /I've saved it/ }).click();
  await p1.getByRole("heading", { name: "Choose what to sync" }).waitFor();
  return true;
});
await step("profiles step lists the Firefox profile and the Profile Group by its group name", async () => {
  await p1.getByLabel("Sync Work group").waitFor();
  await p1.getByLabel("Sync default-release").waitFor();
  await snap(p1, "d1-4-choose-profiles");
  return true;
});
await step("rename, tick both, Start syncing uploads them and shows Done", async () => {
  const row = p1.locator("li", { has: p1.getByLabel("Sync default-release") });
  await row.getByLabel("Name of the synced profile").fill("Wiz main");
  const row2 = p1.locator("li", { has: p1.getByLabel("Sync Work group") });
  if (!(await row2.getByLabel("Sync Work group").isChecked())) throw new Error("profiles should default to ticked on the first device");
  await p1.getByRole("button", { name: "Start syncing" }).click();
  await p1.getByRole("heading", { name: "You're all set" }).waitFor({ timeout: 90_000 });
  await snap(p1, "d1-5-done");
  return /tray/i.test(await body(p1)) && /application menu/i.test(await body(p1));
});
await step("the server has both profiles with a pushed head", async () => {
  const ov = await api("/app/api/overview");
  const names = ov.profiles.map((p) => p.name).sort();
  const pushed = ov.profiles.every((p) => p.layers && Object.values(p.layers).some((l) => l && l.head));
  console.log("    server profiles: " + names.join(", ") + " layers=" + JSON.stringify(ov.profiles.map((p) => Object.fromEntries(Object.entries(p.layers ?? {}).map(([k, v]) => [k, !!v?.head])))));
  return names.join(",") === "Wiz main,Work group" && pushed;
});
await step("Open foxsync leaves the walkthrough for the overview", async () => {
  await p1.getByRole("button", { name: "Open foxsync" }).click();
  await p1.getByText("Wiz main").first().waitFor();
  await snap(p1, "d1-6-overview");
  return true;
});
await step("a reload shows the overview, not the walkthrough again", async () => {
  await p1.reload();
  await p1.getByText("Wiz main").first().waitFor();
  return !(await body(p1)).includes("Set up foxsync");
});

console.log("##### device 2: a second computer of the same account");
const p2 = await newPage();
await p2.goto(URL2);
await step("device 2 gets its own code; approve it via the API as the account owner", async () => {
  await p2.getByTestId("approve-code").waitFor();
  const code = (await p2.getByTestId("approve-code").innerText()).trim();
  await snap(p2, "d2-1-approve-code");
  return (await approve(code)) === 200;
});
let fp = "";
await step("device 2 waits for a key from another device and shows its fingerprint", async () => {
  await p2.getByRole("heading", { name: "Waiting for a key from another device" }).waitFor();
  fp = (await p2.getByTestId("fingerprint").innerText()).trim();
  await snap(p2, "d2-2-waiting-for-key");
  return /^[A-Z2-7]{4}(-[A-Z2-7]{4}){3}$/.test(fp);
});
await step("device 1's GUI shows a banner that a device waits for a key, with a Share key button", async () => {
  await p1.goto(URL1); // only the hash differs: reload to run the overview again
  await p1.reload();
  await p1.getByTestId("key-request").waitFor({ timeout: 25_000 });
  await snap(p1, "d1-7-key-request-banner");
  return true;
});
await step("share the key from device 1: wrong fingerprint is refused, the right one works", async () => {
  await p1.getByTestId("key-request").getByRole("link", { name: /Share key/ }).click();
  await p1.getByRole("button", { name: /Share key…/ }).first().click();
  const dlg = p1.getByRole("dialog");
  const input = dlg.getByLabel(/Key fingerprint shown on/);
  await input.fill("AAAA-AAAA-AAAA-AAAA");
  if (!(await dlg.getByRole("button", { name: "Share key", exact: true }).isDisabled())) throw new Error("a wrong fingerprint enabled the button");
  await input.fill(fp);
  await snap(p1, "d1-8-share-key-dialog");
  await dlg.getByRole("button", { name: "Share key", exact: true }).click();
  await p1.getByText(/can now decrypt your profiles/).first().waitFor();
  return true;
});
await step("device 2 picks the key up by itself and moves to the profile list", async () => {
  await p2.getByRole("heading", { name: "Choose what to sync" }).waitFor({ timeout: 60_000 });
  await snap(p2, "d2-3-choose-profiles");
  return true;
});
await step("device 2 joins the synced profile (its files are replaced, backup first) and shows Done", async () => {
  const row = p2.locator("li", { has: p2.getByLabel("Sync default") });
  await row.getByLabel("Sync default").check();
  await row.getByLabel("How to sync this profile").selectOption("existing");
  await row.getByLabel("Synced profile to join").selectOption({ label: "Wiz main" });
  await snap(p2, "d2-4-join-existing");
  await p2.getByRole("button", { name: "Start syncing" }).click();
  await p2.getByRole("heading", { name: "You're all set" }).waitFor({ timeout: 90_000 });
  await snap(p2, "d2-5-done");
  return true;
});
await step("device 2's profile now holds device 1's marker pref", async () => {
  const prefs = fs.readFileSync(path.join(HOME2, ".mozilla/firefox/xyz789.default/prefs.js"), "utf8");
  return prefs.includes("wizard.marker") && prefs.includes("from-device-1");
});
await step("device 2 finishes and sees the overview with the shared profile", async () => {
  await p2.getByRole("button", { name: "Open foxsync" }).click();
  await p2.getByText("Wiz main").first().waitFor();
  await snap(p2, "d2-6-overview");
  return true;
});

for (const [n, p] of [["device 1", p1], ["device 2", p2]]) if (p.errors.length) bad(n + " page errors", new Error(p.errors.join(" | ")));
for (const c of ctxs) await c.close();
await browser.close();
console.log(`== ${pass} passed, ${fail} failed`);
process.exit(fail ? 1 : 0);
