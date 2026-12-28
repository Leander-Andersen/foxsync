// The computers' pages (DESIGN section 99) at 360 and 1280 px: the list with some 650 computers, one computer, the
// block dialog, what cannot be blocked, what is blocked, the approval page of a blocked computer and that computer's
// own setup page. Driven by agent/scripts/e2e-devices.sh.
import { spawn } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { chromium } from "playwright";
import { launch } from "./launch.mjs";
import { pic } from "./icons.mjs";

const E = process.env;
const need = (k) => E[k] ?? (console.error("missing env " + k), process.exit(2));
const SERVER = need("DV_SERVER"), SHOTS = need("DV_SHOTS"), BOB = need("DV_BOB"), OLD = need("DV_OLD"), ADM = need("DV_ADMIN");
const FS = need("DV_FS"), HW = need("DV_HW"), HOME = need("DV_HOME");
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
const sideways = (page) =>
  page.evaluate(() => {
    const d = document.querySelector("dialog[open]");
    const wide = Math.max(document.documentElement.scrollWidth - window.innerWidth, d ? d.scrollWidth - d.clientWidth : 0);
    return wide > 1 ? `scrolls sideways by ${wide} px` : "";
  });
const shot = (page, name, width, full = true) => pic(page, { path: path.join(SHOTS, `${name}-${width}.png`), fullPage: full });

// the cards on a person's page are closed: open them all
const openCards = async (page) => {
  await page.locator(".fold .ptoggle").first().waitFor();
  for (const t of await page.locator(".fold .ptoggle").all()) if ((await t.getAttribute("aria-expanded")) !== "true") await t.click();
};
const browser = await chromium.launch({ executablePath: findChromium(), args: ["--no-sandbox"] });
const open = async (width, email) => {
  const ctx = await browser.newContext({ viewport: { width, height: 900 }, extraHTTPHeaders: email ? { "x-dev-email": email } : {} });
  const page = await ctx.newPage();
  page.setDefaultTimeout(20_000);
  page.on("pageerror", (e) => bad("script error", e));
  return page;
};
const go = async (page, hash) => {
  await page.goto("about:blank");
  await page.goto(SERVER + "/app/#/" + hash);
  await page.locator("h1").first().waitFor();
  await page.waitForLoadState("networkidle");
  await page.waitForFunction(() => !document.querySelector(".loading"));
};
/** Holds Space on the focused button for as long as a HoldButton wants. */
const hold = async (page, button) => {
  await button.focus();
  await page.keyboard.down("Space");
  await page.waitForTimeout(3300);
  await page.keyboard.up("Space");
};
const dialog = (page) => page.locator("dialog[open]");

for (const width of [1280, 360]) {
  const page = await open(width);
  await step(`${width}px: the list of many computers, 50 at a time`, async () => {
    await go(page, "admin/devices");
    const table = page.getByRole("table", { name: "Computers" });
    await table.waitFor();
    const counts = await page.getByTestId("device-counts").innerText();
    if (!/^6\d\d computers\./.test(counts)) return counts;
    if ((await table.locator("tbody tr").count()) !== 50) return "not 50 rows";
    await shot(page, "list", width, false);
    await page.getByRole("button", { name: "Show 50 more" }).click();
    await page.waitForFunction(() => document.querySelectorAll("table.devices tbody tr").length === 100);
    return sideways(page);
  });
  await step(`${width}px: search and filters stay in the address`, async () => {
    await page.getByRole("searchbox", { name: "Search computer, name or email" }).fill("bob");
    await page.waitForFunction(() => location.hash.includes("q=bob") && document.querySelectorAll("table.devices tbody tr").length < 20);
    await page.getByRole("combobox", { name: "State" }).selectOption("connected");
    await page.waitForFunction(() => location.hash.includes("state=connected"));
    await page.reload();
    await page.getByRole("table", { name: "Computers" }).waitFor();
    if ((await page.getByRole("searchbox").inputValue()) !== "bob") return "the search was lost on reload";
    return sideways(page);
  });
  await step(`${width}px: the account page links to its computers`, async () => {
    await go(page, "admin/devices/" + BOB);
    await page.locator(".admin-page dl a").first().click();
    await openCards(page);
    const link = page.getByTestId("account-computers");
    // the card's title counts those in use; the list behind it, and the page it links to, show revoked ones too
    const n = await page.getByTestId("fold-computers").locator("tbody tr").count();
    await link.click();
    await page.getByTestId("one-account").waitFor();
    await page.waitForFunction((n) => document.querySelectorAll("table.devices tbody tr").length === n, n);
    if ((await page.getByTestId("one-account").innerText()).includes("one account")) return "the account is not named";
    return sideways(page);
  });
  await step(`${width}px: one computer, with the others that have its hardware`, async () => {
    await go(page, "admin/devices/" + BOB);
    await page.getByRole("table", { name: "Same hardware" }).waitFor();
    await shot(page, "computer", width);
    const text = await page.locator(".admin-page").innerText();
    if (!text.includes("4 of 4 parts")) return "no full match listed";
    if (!text.includes("1 of 4 parts")) return "no partial match listed";
    return sideways(page);
  });
  await step(`${width}px: the block dialog shows how many parts match`, async () => {
    await page.getByRole("button", { name: "Block…", exact: true }).click();
    await page.getByTestId("block-dialog").waitFor();
    await shot(page, "block-dialog", width, false);
    const text = await dialog(page).innerText();
    if (!/4 of 4 parts match/.test(text) || !/1 of 4 parts match/.test(text)) return text;
    const box = dialog(page).getByRole("checkbox").first();
    if (await box.isChecked()) {
      await box.uncheck();
      if (!/will be refused too at its next connection/i.test(await dialog(page).innerText())) return "an unticked match reads as not affected";
    }
    const wrong = await sideways(page);
    await page.keyboard.press("Escape");
    await dialog(page).waitFor({ state: "detached" });
    return wrong;
  });
  await step(`${width}px: the administrator's own computer asks for a tick first`, async () => {
    await go(page, "admin/devices/" + ADM);
    await page.getByRole("button", { name: "Block…", exact: true }).click();
    const button = dialog(page).getByRole("button", { name: "Hold to block" });
    await button.waitFor();
    if (!(await button.isDisabled())) return "can be held without the tick";
    await dialog(page).getByRole("checkbox", { name: /your own account/ }).check();
    await tickOnlyKey(page);
    await page.waitForTimeout(100);
    if (await dialog(page).getByRole("button", { name: "Hold to block" }).isDisabled()) return "still off after the tick";
    await page.keyboard.press("Escape");
  });
  await step(`${width}px: without a hardware id the reason stands there and Block is off`, async () => {
    await go(page, "admin/devices/" + OLD);
    await page.getByText("has not sent a hardware id").first().waitFor();
    await shot(page, "no-hardware-id", width);
    if (!(await page.getByRole("button", { name: "Block…", exact: true }).isDisabled())) return "Block can be pressed";
    return sideways(page);
  });
  await page.context().close();
}

/** The second tick, when the computer may be the only one with its account's key (the dialog knows once it has loaded). */
async function tickOnlyKey(page) {
  await dialog(page).getByRole("button", { name: "Hold to block" }).waitFor();
  const box = dialog(page).getByTestId("only-key").getByRole("checkbox");
  if (await box.count()) await box.check();
}

await step("block by holding the button with the keyboard", async () => {
  const page = await open(1280);
  await go(page, "admin/devices/" + BOB);
  await page.getByRole("button", { name: "Block…", exact: true }).click();
  await dialog(page).getByRole("textbox", { name: /Reason/ }).fill("left the company");
  await tickOnlyKey(page);
  await hold(page, dialog(page).getByRole("button", { name: "Hold to block" }));
  await page.getByText("Blocked: it cannot be connected again").waitFor();
  await page.context().close();
});
for (const width of [1280, 360]) {
  const page = await open(width);
  await step(`${width}px: blocked, on its page and in the list`, async () => {
    await go(page, "admin/devices/" + BOB);
    await page.getByText("left the company").waitFor();
    await shot(page, "blocked", width);
    const wrong = await sideways(page);
    await go(page, "admin/devices?state=blocked");
    await page.getByRole("table", { name: "Computers" }).waitFor();
    await shot(page, "blocked-list", width, false);
    return wrong || sideways(page);
  });
  await page.context().close();
  const bob = await open(width, "bob@example.org");
  await step(`${width}px: its owner reads that an administrator blocked it`, async () => {
    await go(bob, "devices");
    await bob.locator("summary", { hasText: "removed computer" }).click();
    await bob.getByText("Blocked by an administrator").first().waitFor();
    return sideways(bob);
  });
  await bob.context().close();
}

// the blocked computer connects again: its own setup page, and the approval page its owner opens
const env = { ...E, FOXSYNC_HOME: HOME, FOXSYNC_TEST_HWID: HW };
let refusedCode = "";
const gui = spawn(FS, ["ui", "--no-open"], { env, stdio: "ignore" });
try {
  const session = path.join(HOME, ".local/share/foxsync/ui-session.json");
  for (let i = 0; i < 100 && !fs.existsSync(session); i++) await new Promise((r) => setTimeout(r, 100));
  const local = await open(1280);
  let code = "";
  await step("the blocked computer asks again", async () => {
    await local.goto(await launch(JSON.parse(fs.readFileSync(session, "utf8")).url));
    await local.getByRole("textbox").first().fill(SERVER);
    await local.getByRole("button", { name: "Continue" }).click();
    await local.getByRole("heading", { name: "Approve this computer" }).waitFor();
    if (!(await local.getByTestId("setup-server").innerText()).includes(new URL(SERVER).host)) return "the server is not named on this step";
    code = (await local.locator("body").innerText()).match(/\b[A-HJKMNP-Z2-9]{4}-[A-HJKMNP-Z2-9]{4}\b/)?.[0] ?? "";
    refusedCode = code;
    return code ? "" : "no code on the page";
  });
  const bob = await open(1280, "bob@example.org");
  await step("the approval page turns it away and offers only Close", async () => {
    await go(bob, "enroll?code=" + code);
    const box = bob.getByTestId("enroll-blocked");
    await box.waitFor();
    for (const width of [1280, 360]) {
      await bob.setViewportSize({ width, height: 900 });
      await shot(bob, "approval-blocked", width);
    }
    const buttons = await box.getByRole("button").allInnerTexts();
    if (buttons.join() !== "Close") return "buttons: " + buttons.join(", ");
    return sideways(bob);
  });
  await step("the computer itself says that it is blocked", async () => {
    await local.getByRole("heading", { name: "This computer is blocked" }).waitFor().catch(async (e) => {
      throw new Error((await local.locator("body").innerText()).replace(/\s+/g, " ").slice(0, 400) + " / " + e.message.split("\n")[0]);
    });
    if (!(await local.locator("body").innerText()).includes(refusedCode)) return "the code to give the administrator is not shown";
    for (const width of [1280, 360]) {
      await local.setViewportSize({ width, height: 900 });
      await shot(local, "own-message", width);
      const wrong = await sideways(local);
      if (wrong) return wrong;
    }
  });
} finally {
  gui.kill("SIGTERM");
}

for (const width of [1280, 360]) {
  const page = await open(width);
  await step(`${width}px: the refused computer is found by its code`, async () => {
    await go(page, "admin/devices");
    await page.getByRole("link", { name: /^Turned away/ }).click();
    await page.getByRole("table", { name: "Turned away" }).waitFor();
    await page.getByRole("searchbox").fill(refusedCode);
    await page.waitForFunction(() => location.hash.includes("q=") && document.querySelectorAll("table tbody tr").length === 1);
    const text = await page.locator("table").innerText();
    if (!text.includes(refusedCode) || !/4 of 4 parts/.test(text)) return text;
    await shot(page, "refused", width);
    if (width === 1280) return sideways(page);
    await page.getByRole("button", { name: /^Let .* in$/ }).click();
    await shot(page, "let-in-dialog", width, false);
    const wrong = await sideways(page);
    await hold(page, dialog(page).getByRole("button", { name: "Hold to let in" }));
    await page.getByText("Let in", { exact: true }).waitFor();
    return wrong;
  });
  await page.context().close();
}

await step("unblock by holding the button", async () => {
  const page = await open(360);
  await go(page, "admin/devices/" + BOB);
  await page.getByRole("button", { name: "Unblock…", exact: true }).click();
  await shot(page, "unblock-dialog", 360, false);
  await hold(page, dialog(page).getByRole("button", { name: "Hold to unblock" }));
  await page.getByRole("button", { name: "Block…", exact: true }).waitFor();
});
await browser.close();
console.log(`== ${pass} passed, ${fail} failed`);
process.exit(fail ? 1 : 0);
