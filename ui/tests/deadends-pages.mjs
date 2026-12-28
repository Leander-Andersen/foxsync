// Ways back that the pages offer. Driven by agent/scripts/e2e-deadends-pages.sh, which seeds three accounts and starts
// the servers. The steps run in order: the later ones merge accounts, disable and revoke, and stop the server.
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { chromium } from "playwright";
import { launch } from "./launch.mjs";
import { pic } from "./icons.mjs";

const need = (k) => process.env[k] ?? (console.error("missing env " + k), process.exit(2));
const SERVER = need("GUI_SERVER"), SHOTS = need("GUI_SHOTS"), A = need("GUI_A"), C = need("GUI_C");
const KEY_A = need("GUI_KEY_A"), KEY_B = need("GUI_KEY_B"), KEY_C = need("GUI_KEY_C");

let pass = 0, fail = 0;
async function step(name, fn) {
  try {
    if ((await fn()) === false) throw new Error("check is false");
    pass++, console.log("  PASS: " + name);
  } catch (e) {
    fail++, console.log("  FAIL: " + name + " -- " + String(e.message ?? e).split("\n").slice(0, 3).join(" | "));
  }
}
const api = async (p, init = {}, who = "dev@localhost") => {
  const r = await fetch(SERVER + p, { ...init, headers: { "X-Dev-Email": who, "Content-Type": "application/json", Origin: SERVER } });
  if (!r.ok) throw new Error(p + ": HTTP " + r.status + " " + (await r.text()));
  return r.json();
};
// the cards on a person's page are closed: open them all
const openCards = async (page) => {
  await page.locator(".fold .ptoggle").first().waitFor();
  for (const t of await page.locator(".fold .ptoggle").all()) if ((await t.getAttribute("aria-expanded")) !== "true") await t.click();
};
const account = async (name) => (await api("/app/api/admin/accounts")).accounts.find((a) => a.name === name);

function findChromium() {
  const base = path.join(os.homedir(), ".cache", "ms-playwright");
  for (const d of fs.readdirSync(base).filter((d) => d.startsWith("chromium")).sort().reverse())
    for (const p of ["chrome-headless-shell-linux64/chrome-headless-shell", "chrome-linux64/chrome"]) if (fs.existsSync(path.join(base, d, p))) return path.join(base, d, p);
  throw new Error("no cached Chromium in " + base);
}
const browser = await chromium.launch({ executablePath: findChromium(), args: ["--no-sandbox"] });
const errors = [];
async function newPage() {
  const page = await (await browser.newContext({ viewport: { width: 1280, height: 900 } })).newPage();
  page.setDefaultTimeout(8_000);
  page.on("pageerror", (e) => errors.push(String(e)));
  return page;
}
// a screenshot at desktop and at phone width; neither may scroll sideways
async function shot(page, name) {
  for (const [w, h, tag] of [[1280, 900, "desktop"], [390, 844, "phone"]]) {
    await page.setViewportSize({ width: w, height: h });
    await pic(page, { path: path.join(SHOTS, `${name}-${tag}.png`), fullPage: true });
    if (!(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1))) throw new Error(`${name}: scrolls sideways at ${w}`);
  }
  await page.setViewportSize({ width: 1280, height: 900 });
}
const see = (page, sel) => page.locator(sel).first().waitFor();
const body = async (page) => (await page.locator("body").innerText()).replace(/\s+/g, " ");

const web = await newPage();
const local = await newPage();
const open = (hash) => web.goto(SERVER + "/app/" + hash);
const openLocal = async (p, url, route) => {
  await p.goto("about:blank");
  await p.goto(await launch(url, route));
};

console.log("##### deleted profiles can be brought back");
// the list is behind a closed line ("1 deleted profile") unless there is nothing else on the page
async function openDeleted(page) {
  const box = page.getByTestId("deleted-profiles").locator("details");
  if ((await box.getAttribute("open")) === null) await box.locator("summary").click();
}
async function deleteProfile(name) {
  await open("#/");
  await web.getByRole("link", { name, exact: true }).click();
  await web.getByRole("button", { name: "Delete…" }).click();
  await web.getByRole("dialog").getByRole("button", { name: "Delete profile" }).hover();
  await web.mouse.down();
  await web.waitForTimeout(3300);
  await web.mouse.up();
  await web.locator(".toast").getByRole("button", { name: "Undo" }).waitFor();
}
await step("the confirmation has an Undo that works on another page", async () => {
  await deleteProfile("Shop");
  await shot(web, "web-deleted-toast");
  await web.getByRole("link", { name: "Account", exact: true }).first().click();
  await web.locator(".toast").getByRole("button", { name: "Undo" }).click();
  await web.getByText('"Shop" is back.').waitFor();
  await open("#/");
  await web.getByRole("link", { name: "Shop", exact: true }).waitFor();
  return (await web.getByTestId("deleted-profiles").count()) === 0;
});
await step("the overview lists deleted profiles, also after a reload", async () => {
  await deleteProfile("Shop");
  await open("#/");
  await web.reload();
  await see(web, '[data-testid="deleted-profiles"]');
  if ((await web.getByTestId("deleted-row").isVisible()) || (await web.getByTestId("deleted-summary").innerText()) !== "1 deleted profile") return false;
  await openDeleted(web);
  await web.getByTestId("deleted-profiles").getByText("Removed for good").first().waitFor(); // the dates come after the list
  const t = await web.getByTestId("deleted-profiles").innerText();
  await shot(web, "web-overview-one-deleted");
  return t.includes("Shop") && /kept for 30 days/i.test(t) && /Removed for good/i.test(t);
});
await step("the local page lists them too and leads to where undo is done", async () => {
  await openLocal(local, A, "/");
  await see(local, '[data-testid="deleted-profiles"]');
  await openDeleted(local);
  const href = await local.getByTestId("deleted-profiles").getByRole("link", { name: /Undo delete/ }).getAttribute("href");
  await shot(local, "local-overview-one-deleted");
  return href.startsWith(SERVER + "/app/#/profile/");
});
await step("with only deleted profiles the list is there next to the three steps", async () => {
  await deleteProfile("Work");
  await open("#/");
  await see(web, '[data-testid="deleted-profiles"]');
  await web.reload();
  await see(web, '[data-testid="deleted-profiles"]');
  await shot(web, "web-overview-all-deleted");
  return (await web.getByTestId("deleted-row").count()) === 2 && (await web.getByTestId("deleted-row").first().isVisible());
});
await step("an administrator sees them in the account's details", async () => {
  await open("#/admin/accounts/" + (await account("dev@localhost")).id);
  await openCards(web);
  await see(web, '[data-testid="admin-deleted"]');
  const t = await web.getByTestId("admin-deleted").innerText();
  await shot(web, "web-admin-deleted");
  return t.includes("Work") && t.includes("Shop");
});
await step("Undo delete in the list brings a profile back", async () => {
  for (const n of ["Work", "Shop"]) {
    await open("#/");
    await openDeleted(web);
    await web.getByTestId("deleted-row").filter({ hasText: n }).getByRole("button", { name: "Undo delete" }).click();
    await web.getByRole("link", { name: n, exact: true }).waitFor();
  }
  return (await web.getByTestId("deleted-profiles").count()) === 0;
});

console.log("##### the Account page takes a recovery key");
const enterKey = async (key) => {
  const card = local.getByTestId("enter-recovery");
  await card.waitFor();
  if (!(await card.getByTestId("recovery-input").count())) await card.getByRole("button", { name: "Enter recovery key" }).click();
  await card.getByTestId("recovery-input").fill(key);
  await card.getByRole("button", { name: "Unlock" }).click();
};
await step("a correct key of another account says so; a typing mistake says so", async () => {
  await openLocal(local, A, "/account");
  await enterKey(KEY_B);
  await local.getByText(/belongs to a different account/).waitFor();
  await enterKey(KEY_B.slice(0, -1) + (KEY_B.endsWith("q") ? "p" : "q"));
  await local.getByText(/typing mistake/).waitFor();
  await shot(local, "local-account-enter-key");
});
await step("after a merge the locked profile links to the field, and the second key opens it", async () => {
  const [a, b] = [await account("dev@localhost"), await account("Bob")];
  await api(`/app/api/admin/accounts/${a.id}/merge`, { method: "POST", body: JSON.stringify({ source: b.id }) });
  await openLocal(local, A, "/devices");
  await local.locator("main").getByRole("link", { name: "Enter recovery key" }).waitFor();
  await shot(local, "local-devices-locked");
  await openLocal(local, A, "/");
  await local.locator(".pcard.needkey").waitFor();
  await shot(local, "local-overview-locked");
  await local.locator(".pcard.needkey button.ptoggle").click();
  await local.locator(".pcard.needkey").getByRole("link", { name: "Enter recovery key" }).click();
  await see(local, '[data-testid="enter-recovery"] [data-testid="recovery-input"]');
  await openLocal(local, A, "/");
  await local.locator(".problems").getByRole("link", { name: "Enter recovery key" }).click();
  await see(local, '[data-testid="recovery-input"]');
  await openLocal(local, A, "/");
  await local.locator(".pcard.needkey h3 a").click();
  await local.locator(".banner").getByRole("link", { name: "Enter recovery key" }).click();
  await enterKey(KEY_B);
  await local.getByText(/Recovery key accepted/).waitFor();
  await openLocal(local, A, "/");
  await local.getByRole("link", { name: "Garden", exact: true }).waitFor();
  await local.waitForFunction(() => !document.querySelector(".pcard.needkey"));
});
await step("the website names the place and has no field", async () => {
  await open("#/devices");
  await web.reload(); // the accounts were merged behind this tab's back
  await see(web, "text=Enter recovery key");
  await shot(web, "web-devices-missing-key");
  await open("#/account");
  await web.getByRole("heading", { name: "Encryption keys" }).waitFor();
  return (await web.getByTestId("recovery-input").count()) === 0 && (await web.getByTestId("enter-recovery").count()) === 0;
});

console.log("##### the recovery key can be shown while the server refuses or is away");
const secrets = [KEY_A, KEY_C];
async function showKey(p, key, name) {
  await p.getByRole("button", { name: "Show recovery key" }).click();
  await p.getByRole("button", { name: "I understand, show the key" }).click();
  await see(p, '[data-testid="shown-recovery-key"]');
  const shown = await p.getByTestId("shown-recovery-key").allInnerTexts();
  if (!shown.map((s) => s.trim()).includes(key)) throw new Error("another key is shown");
  if (secrets.some((s) => p.url().includes(s))) throw new Error("key in the address");
  await shot(p, name);
}
const other = await newPage();
await step("disabled account: the Account page shows what is known here, and the key", async () => {
  await api(`/app/api/admin/accounts/${(await account("Carol")).id}/disable`, { method: "POST", body: "{}" });
  await openLocal(other, C, "/account");
  await see(other, '[data-testid="account-local"]');
  await showKey(other, KEY_C, "local-account-disabled");
});
await step("uninstall with the key ticked for deletion offers to show it", async () => {
  await openLocal(other, C, "/uninstall");
  await other.getByRole("checkbox").check();
  await showKey(other, KEY_C, "local-uninstall-key");
});
await step("revoked computer: the key is still shown", async () => {
  const carol = (await account("Carol")).id;
  await api(`/app/api/admin/accounts/${carol}/enable`, { method: "POST", body: "{}" });
  const dev = (await api(`/app/api/admin/accounts/${carol}`)).devices[0].id;
  await api(`/app/api/devices/${dev}`, { method: "DELETE" }, "carol@example.org");
  await openLocal(other, C, "/account");
  await see(other, '[data-testid="connect-again"]');
  await showKey(other, KEY_C, "local-account-revoked");
});
await step("server unreachable: the key is still shown, on Account and on Uninstall", async () => {
  execFileSync("bash", [need("GUI_WORKER"), "stop"], { stdio: "ignore" });
  await openLocal(local, A, "/account");
  await see(local, '[data-testid="account-local"]');
  await showKey(local, KEY_A, "local-account-offline");
  await openLocal(local, A, "/uninstall");
  await local.getByRole("checkbox").check();
  await showKey(local, KEY_A, "local-uninstall-offline");
});
await step("no page errors", async () => errors.length === 0 || (console.log(errors), false));

await browser.close();
console.log(`== ${pass} passed, ${fail} failed`);
process.exit(fail ? 1 : 0);
