// The Invitations page in a real browser against a local worker and a made-up Cloudflare (agent/scripts/e2e-invites.sh):
// PHASE=unset: nothing is set up; PHASE=set: a file of 312 rows, the login list, one person, the states of the list.
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { chromium } from "playwright";
import { pic } from "./icons.mjs";

const E = process.env;
const need = (k) => E[k] ?? (console.error("missing env " + k), process.exit(2));
const SERVER = need("IV_SERVER"), SHOTS = need("IV_SHOTS"), PHASE = need("IV_PHASE");
let pass = 0, fail = 0;
async function step(name, fn) {
  try {
    const why = await fn();
    if (why) (fail++, console.log(`  FAIL: ${name} -- ${why}`));
    else (pass++, console.log("  PASS: " + name));
  } catch (e) {
    fail++;
    console.log(`  FAIL: ${name} -- ${String(e.message ?? e).split("\n").slice(0, 4).join(" | ")}`);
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
const errors = [];
function watch(page) {
  page.setDefaultTimeout(30_000);
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("console", (m) => m.type() === "error" && !m.text().startsWith("Failed to load resource") && errors.push(m.text()));
}
async function open(width) {
  const ctx = await browser.newContext({ viewport: { width, height: 900 } });
  const page = await ctx.newPage();
  watch(page);
  await page.goto(SERVER + "/app/#/admin/invites");
  await page.getByRole("heading", { name: "Invitations", level: 1 }).waitFor();
  await page.waitForLoadState("networkidle");
  await page.waitForFunction(() => !document.querySelector(".admin-page .loading"));
  return page;
}
const wide = (page) => page.evaluate(() => (document.documentElement.scrollWidth - window.innerWidth > 1 ? `scrolls sideways by ${document.documentElement.scrollWidth - window.innerWidth} px` : ""));
const shot = async (page, name) => {
  await pic(page, { path: path.join(SHOTS, `${name}-${page.viewportSize().width}.png`), fullPage: true });
  return wide(page);
};
const hold = async (page, button) => {
  await button.focus();
  await page.keyboard.down("Space");
  await page.waitForTimeout(3300);
  await page.keyboard.up("Space");
};

if (PHASE === "unset") {
  for (const width of [1280, 360]) {
    const page = await open(width);
    await step(`${width}px: nothing set up and nobody invited says what to do`, async () => {
      await page.getByText("No invitations yet").waitFor();
      await page.getByText("No mail is sent").waitFor();
      await page.getByText("cannot add people to the Cloudflare login list").waitFor();
      return shot(page, "not-set-up-empty");
    });
    await step(`${width}px: the addresses to add by hand, by keyboard`, async () => {
      await page.getByRole("button", { name: "Show the addresses" }).press("Enter");
      const box = page.getByRole("textbox", { name: "Addresses for the login list" });
      await box.waitFor();
      if (!(await box.inputValue()).includes("dev@localhost")) return "the administrator is not among them";
      return shot(page, "not-set-up-addresses");
    });
    await page.context().close();
  }
}

if (PHASE === "set") {
  const csv = need("IV_CSV");
  const preview = async (page) => {
    await page.getByRole("button", { name: "Invite from a file" }).press("Enter");
    await page.locator('input[type="file"]').setInputFiles(csv);
    await page.getByRole("button", { name: /^Invite [\d,]+ (people|person)$/ }).waitFor();
  };
  const narrow = await open(360);
  await step("360px: the preview of 315 rows", async () => {
    await preview(narrow);
    await narrow.getByRole("button", { name: /^Show 1 without/ }).click();
    await narrow.getByText("Meeting room 3").waitFor();
    return shot(narrow, "preview");
  });
  await step("360px: nothing is stored by the preview", async () => {
    const r = await (await fetch(SERVER + "/app/api/admin/invites?limit=200&q=person")).json();
    return r.total ? r.total + " invitations exist" : "";
  });
  await narrow.context().close();

  const page = await open(1280);
  await step("1280px: the preview groups the rows", async () => {
    await preview(page);
    const text = await page.locator(".admin-page").innerText();
    const want = ["315 rows, separated by semicolons", "2 share an address with another row", "1 refused before", "is also in row", "268 can be invited", "6 have asked for access", "21 guests", "5 disabled in Microsoft", "9 already have an account", "2 twice in the file", "1 without a usable address"];
    const missing = want.filter((w) => !text.includes(w));
    if (missing.length) return "missing: " + missing.join(" / ") + " in " + text.slice(0, 900);
    await page.getByRole("button", { name: /^Show 1 without/ }).click();
    return shot(page, "preview");
  });
  await step("1280px: search and ticks, then invite", async () => {
    await page.getByRole("searchbox", { name: "Search in the preview" }).fill("guest1@");
    await page.getByRole("checkbox", { name: /guest1@example\.com/ }).check();
    await page.getByRole("button", { name: "Invite 275 people" }).waitFor();
    await page.getByRole("checkbox", { name: /guest1@example\.com/ }).uncheck();
    await page.getByRole("searchbox", { name: "Search in the preview" }).fill("");
    await page.getByRole("button", { name: "Invite 274 people" }).click();
    await page.getByRole("heading", { name: "274 invited" }).waitFor({ timeout: 60_000 });
    return shot(page, "file-done");
  });
  await step("1280px: the list, while the server fills the login list", async () => {
    await page.getByRole("button", { name: "Back to invitations" }).first().click();
    await page.getByRole("table", { name: "Invitations" }).waitFor();
    await page.getByText("The login list is being updated").waitFor();
    await page.getByText("The login list is being updated").waitFor({ state: "detached", timeout: 90_000 });
    return shot(page, "list-after");
  });
  await page.context().close();

  for (const width of [1280, 360]) {
    const page = await open(width);
    await step(`${width}px: somebody refused before is invited only after being asked`, async () => {
      await page.getByRole("button", { name: "Invite one person" }).press("Enter");
      await page.getByRole("textbox", { name: "Email address" }).fill("refused2@example.org");
      await page.keyboard.press("Enter");
      await page.getByText("This person was refused before").waitFor();
      const why = await shot(page, "refused-before");
      if (width === 1280) return why;
      await hold(page, page.getByRole("button", { name: "Hold to invite anyway" }));
      await page.getByText("refused2@example.org is invited").waitFor();
      return why;
    });
    await page.context().close();
  }

  for (const width of [1280, 360]) {
    const page = await open(width);
    await step(`${width}px: one person, and the same one again`, async () => {
      await page.getByRole("button", { name: "Invite one person" }).press("Enter");
      const mail = `one.person${width}@example.org`;
      await page.getByRole("textbox", { name: "Email address" }).fill(mail);
      await page.getByRole("textbox", { name: "Name (may be left empty)" }).fill("One Person");
      await page.keyboard.press("Enter");
      await page.getByText(`${mail} is invited`).waitFor();
      const why = await shot(page, "one-person");
      await page.getByRole("textbox", { name: "Email address" }).fill(mail);
      await page.keyboard.press("Enter");
      await page.getByText(`${mail} is already invited`).waitFor();
      return why;
    });
    await step(`${width}px: withdraw needs the hold`, async () => {
      await page.getByRole("searchbox", { name: "Search" }).fill(`one.person${width}`);
      await page.waitForFunction(() => document.querySelectorAll('[data-testid="invite-row"]').length === 1);
      const b = page.locator('[data-testid="invite-row"] button', { hasText: "Hold to withdraw" });
      await b.click();
      await page.getByText("Hold for 3 seconds").first().waitFor();
      await hold(page, b);
      await page.locator('[data-testid="invite-row"]', { hasText: "Withdrawn" }).waitFor();
    });
    await step(`${width}px: check the login list and remove a strange entry`, async () => {
      await page.getByRole("button", { name: "Check now" }).click();
      const strange = `stranger${width}@example.net`;
      await page.getByRole("checkbox", { name: strange }).check();
      const why = await shot(page, "login-list");
      await hold(page, page.getByRole("button", { name: /^Hold to remove 1 from the login list/ }));
      await page.getByRole("checkbox", { name: strange }).waitFor({ state: "detached" });
      return why;
    });
    await page.context().close();
  }

  // states that need a mail server or a broken one: the list's answer is made up here
  const row = (email, state, more = {}) => ({ email, alias: null, name: "Person Example", state, created_at: Date.now() - 3600_000, created_by: "dev@localhost", expires_at: Date.now() + 86400_000, sent_at: null, mail_error: null, list_pending: false, ...more });
  const listed = { configured: true, used: 212, max: 1000, missing: 4, pending: 0, removals: 0, refused_removals: [], last_error: null, checked_at: Date.now() - 7200_000 };
  const answers = {
    progress: { invites: [row("ola@example.org", "sent"), row("per@example.org", "waiting"), row("kari@example.org", "used")], next_cursor: null, total: 3, mail_ready: true, mail_stopped: null, waiting: 228, failed: 0, list: { ...listed, pending: 148 } },
    failures: {
      invites: [row("per@example.org", "failed", { mail_error: "recipient_refused:550" }), row("a.very.long.address.of.somebody@department.example.org", "waiting", { list_pending: true, alias: "login.name@tenant.example.org" }), row("old@example.org", "expired"), row("nomail@example.org", "no_mail")],
      next_cursor: null, total: 4, mail_ready: true, mail_stopped: "login:535", waiting: 40, failed: 1, failed_again: 0, list: { ...listed, pending: 12, last_error: "token_refused" },
    },
    held: {
      invites: [row("per@example.org", "failed", { mail_error: "timeout" }), row("typo@example.org", "failed", { mail_error: "list_refused", list_refused: "typo@example.org" }), row("ola@example.org", "sent", { alias: "ola.login@example.org", list_refused: "ola.login@example.org" })],
      next_cursor: null, total: 3, mail_ready: true, mail_stopped: null, mail_held: { error: "refused", until: Date.now() + 600_000 }, waiting: 40, failed: 2, failed_again: 2, list: { ...listed, pending: 1, missing: 1, last_error: "bad_answer", refused_removals: ["gone@example.org"] },
    },
  };
  for (const [name, answer] of Object.entries(answers)) {
    for (const width of [1280, 360]) {
      const ctx = await browser.newContext({ viewport: { width, height: 900 } });
      const page = await ctx.newPage();
      watch(page);
      await page.route("**/app/api/admin/invites?*", (r) => r.fulfill({ json: answer }));
      await page.route("**/app/api/admin/invites/run", (r) => r.fulfill({ json: { waiting: 228, sent: 20, failed: 0, next_at: Date.now() + 60_000, stopped: null, list: { configured: true, pending: 148, removals: 0, error: null, next_at: null } } }));
      await step(`${width}px: ${name}`, async () => {
        await page.goto(SERVER + "/app/#/admin/invites");
        await page.getByRole("table", { name: "Invitations" }).waitFor();
        await page.getByText({ progress: "The server continues.", failures: "Sending mail has stopped", held: "The mail server cannot be reached" }[name]).first().waitFor();
        if (name === "held") await page.getByRole("button", { name: "Send all failed again" }).waitFor();
        return shot(page, name);
      });
      await ctx.close();
    }
  }
}
await step("no script errors", async () => errors.slice(0, 3).join(" | "));
await browser.close();
console.log(`== ${pass} passed, ${fail} failed`);
process.exit(fail ? 1 : 0);
