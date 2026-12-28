import { execFileSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { chromium } from "playwright";
import { pic } from "./icons.mjs";

const E = process.env;
const need = (k) => E[k] ?? (console.error("missing env " + k), process.exit(2));
const SERVER = need("DP_SERVER"), SHOTS = need("DP_SHOTS");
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
const api = async (p) => (await fetch(SERVER + "/app/api/admin/" + p)).json();
const all = (await api("accounts")).accounts;
const byMail = (m) => all.find((a) => a.identities.includes(m)).id;
const own = byMail("dev@localhost"), alex = byMail("alex.example@example.org"), shop = byMail("shop.counter@example.org");

const WIDTHS = [360, 1280];
const browser = await chromium.launch({ executablePath: findChromium(), args: ["--no-sandbox"] });
const pages = [];
for (const width of WIDTHS) {
  const ctx = await browser.newContext({ viewport: { width, height: 900 } });
  const page = await ctx.newPage();
  page.setDefaultTimeout(20_000);
  pages.push([width, page]);
}

/** No sideways scrolling, and on a narrow screen buttons high enough for a finger. */
const layout = (page, width) =>
  page.evaluate((narrow) => {
    const wide = document.documentElement.scrollWidth - window.innerWidth;
    if (wide > 1) return `scrolls sideways by ${wide} px`;
    if (!narrow) return "";
    const low = [...document.querySelectorAll('[data-testid="delete-account"] .btn, [data-testid="login-list"] .btn')].filter((b) => b.getBoundingClientRect().height < 43);
    return low.map((b) => "button too low: " + b.textContent).join(", ");
  }, width < 640);

// a hold button: Space held for three seconds
async function held(button) {
  await button.focus();
  await button.page().keyboard.down("Space");
  await button.page().waitForTimeout(3300);
  await button.page().keyboard.up("Space");
}


const shot = async (page, width, name) => {
  await pic(page, { path: path.join(SHOTS, `${name}-${width}.png`), fullPage: true });
  return layout(page, width);
};
// the cards on a person's page are closed: open them all
const openCards = async (page) => {
  await page.locator(".fold .ptoggle").first().waitFor();
  for (const t of await page.locator(".fold .ptoggle").all()) if ((await t.getAttribute("aria-expanded")) !== "true") await t.click();
};
const open = async (page, hash) => {
  await page.goto("about:blank");
  await page.goto(SERVER + "/app/#/admin/" + hash);
  await page.locator(".admin-page h1").first().waitFor();
  await page.waitForLoadState("networkidle");
  if (/^accounts\/./.test(hash) && (await page.locator(".fold").count())) await openCards(page);
};
/** The same state at both widths. */
const both = async (name, hash, ready, before) => {
  for (const [width, page] of pages)
    await step(`${width}px: ${name}`, async () => {
      if (before) await before(page);
      await open(page, hash);
      await ready(page);
      const why = await shot(page, width, name);
      await page.unrouteAll({ behavior: "ignoreErrors" });
      return why;
    });
};
const sees = (page, text) => page.getByText(text).first().waitFor();
const answer = (part, body, status = 200) => (page) => page.route((u) => u.pathname.includes(part), (r) => r.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) }));

const section = (page) => page.getByTestId("delete-account");
const openForm = async (page) => {
  await section(page).getByRole("button", { name: "Delete this account…" }).click();
  await sees(page, "What goes");
};
const button = (page) => section(page).getByRole("button", { name: "Hold to delete the account" });
const field = (page) => section(page).getByRole("textbox");

await both("01-list-empty", "deletions", (p) => sees(p, "No account has been deleted"));
await both("02-account-button", "accounts/" + alex, (p) => section(p).getByRole("button", { name: "Delete this account…" }).waitFor());
await both("03-form", "accounts/" + alex, async (p) => {
  await openForm(p);
  for (const t of ["1 email address", "1 computer", "1 synced profile", "cannot be undone", "The browser profiles stay as they are", "up to 30 days", "To do by hand"]) await sees(p, t);
  await field(p).fill("someone@example.org");
  await sees(p, "Does not match yet.");
  if (!(await button(p).isDisabled())) throw new Error("the button can be used with a wrong address");
});
await both("04-form-typed", "accounts/" + alex, async (p) => {
  await openForm(p);
  await field(p).fill(" Alex.Example@example.org ");
  if (await button(p).isDisabled()) throw new Error("the button stays off");
});
await both("05-own-account", "accounts/" + own, async (p) => {
  await sees(p, "This is your own account");
  if (await section(p).getByRole("button", { name: "Delete this account…" }).count()) throw new Error("the delete button is there");
});

const preview = await api(`accounts/${alex}/deletion-preview`);
const refusals = { bootstrap_admin: "BOOTSTRAP_ADMINS", last_admin: "No other administrator", start_over_running: "starting over with a new key" };
let k = 6;
for (const [code, words] of Object.entries(refusals))
  await both(`0${k++}-refused-${code}`, "accounts/" + alex, (p) => sees(p, words), answer("/deletion-preview", { ...preview, refused: code }));

await both("09-delete-refused-by-the-server", "accounts/" + alex, async (p) => {
  await openForm(p);
  await field(p).fill("alex.example@example.org");
  await p.route((u) => u.pathname.endsWith("/delete"), (r) => r.fulfill({ status: 409, contentType: "application/json", body: '{"error":"confirm_mismatch"}' }));
  await button(p).focus();
  await p.keyboard.down("Enter");
  await sees(p, "Nothing was deleted");
  await p.keyboard.up("Enter");
  await sees(p, "not one of this account's addresses");
});

// From here on the server's own answers. An administrator's address is taken off Alex's account on the page: it keeps
// its rights, the page says so, and the deletion form then names it as an earlier address.
const post = (p, body) => fetch(SERVER + "/app/api/admin/" + p, { method: "POST", headers: { origin: SERVER, "content-type": "application/json" }, body: JSON.stringify(body) });
const BEFORE = "alex.before@example.org";
await post(`accounts/${alex}/identities`, { email: BEFORE });
await post("admins", { email: BEFORE });
await step("360px: detaching an administrator's address says that it stays one, and where to change that", async () => {
  const p = pages[0][1];
  await open(p, "accounts/" + alex);
  await p.getByTestId("fold-emails").locator("li", { hasText: BEFORE }).getByRole("button", { name: "Remove…" }).click();
  await held(p.getByRole("button", { name: "Hold to remove the address" }));
  await sees(p, BEFORE + " is still an administrator");
  const href = await p.getByTestId("still-admin").getByRole("link", { name: "Admins" }).getAttribute("href");
  if (href !== "#/admin/admins") return "the link goes to " + href;
  return shot(p, 360, "20-still-admin");
});
await both("21-form-earlier-address", "accounts/" + alex, async (p) => {
  await openForm(p);
  await sees(p, "really this person's");
  await p.getByTestId("former-addresses").getByText(BEFORE).waitFor();
  await sees(p, "Copy the addresses");
});

// the real thing, by keyboard only, at 360 px
const [narrow, wide] = [pages[0][1], pages[1][1]];
let id = "";
await step("delete by keyboard: a short press does nothing, holding Enter deletes and opens the progress", async () => {
  await open(narrow, "accounts/" + alex);
  await section(narrow).getByRole("button", { name: "Delete this account…" }).focus();
  await narrow.keyboard.press("Enter");
  await field(narrow).focus();
  await narrow.keyboard.type("alex.example@example.org");
  await narrow.keyboard.press("Tab");
  await narrow.keyboard.press("Enter");
  await narrow.waitForTimeout(500);
  if (!narrow.url().includes("accounts/")) return "a short press deleted";
  await narrow.keyboard.down("Enter");
  await narrow.waitForURL(/#\/admin\/deletions\//);
  await narrow.keyboard.up("Enter");
  id = narrow.url().split("/").pop();
});
await step("360px: the progress waits for the second check and says until when", async () => {
  await sees(narrow, "It finishes by itself");
  await sees(narrow, "Copy the address");
  return shot(narrow, 360, "10-progress-waiting");
});
await both("11-progress-waiting-after-reload", "deletions/" + id, (p) => sees(p, "It finishes by itself"));
await both("12-account-being-deleted", "accounts/" + alex, (p) => sees(p, "See how far it is"));
await both("13-accounts-with-one-not-finished", "accounts", (p) => p.getByRole("link", { name: "Deletions (1 not finished)" }).waitFor());

const real = await api("deletions/" + id);
const running = { ...real, step: "blobs", done: 1240, of: 8000, waits_until: null, list_pending: 2, counts: { emails: 2, devices: 3, profiles: 2, versions: 214, bytes: 1288490188 }, name: "Kari Example" };
await both("14-progress-files", "deletions/" + id, (p) => sees(p, "1,240 of 8,000 files"), answer("/deletions/", running));
const failed = { ...running, state: "failed", step: "profiles", done: 1, of: 2, error_code: "storage_unavailable", retry_at: Date.now() + 3600_000, files_waiting: 40 };
await both("15-progress-failed", "deletions/" + id, async (p) => {
  await sees(p, "It stopped at");
  await sees(p, "The file storage did not answer.");
  await sees(p, "next after");
  await sees(p, "40 backup files still to be removed");
  await p.getByRole("button", { name: "Try again now" }).waitFor();
  await sees(p, "waiting longer after each failure");
}, answer("/deletions/", failed));
const done = { ...running, state: "done", step: "sweep", name: null, list_pending: null, finished_at: Date.now() };
await both("16-progress-done", "deletions/" + id, (p) => sees(p, "Removed: 2 email addresses, 3 computers"), answer("/deletions/", done));
await both("16b-progress-merged-away", "deletions/" + id, (p) => sees(p, "merged into another one"), answer("/deletions/", { ...done, merged_away: true }));
await both("17-progress-not-found", "deletions/nothing", (p) => sees(p, "no such deletion"), answer("/deletions/", { error: "deletion_not_found" }, 404));
await both("18-list", "deletions", (p) => sees(p, "Not finished"));
await both("19-list-all-kinds", "deletions", (p) => sees(p, "Finished"), answer("/admin/deletions", { deletions: [running, { ...failed, id: "b" }, { ...done, id: "c" }] }));

await step("1280px: from Accounts to the list and into the deletion by keyboard", async () => {
  await open(wide, "accounts");
  await wide.getByRole("link", { name: /^Deletions/ }).focus();
  await wide.keyboard.press("Enter");
  await wide.getByRole("list", { name: "Not finished" }).getByRole("link").focus();
  await wide.keyboard.press("Enter");
  await sees(wide, "It finishes by itself");
});

// A deletion that really fails (its note is broken on purpose, see e2e-deletionpages.sh): the server's words, not made up ones.
if (E.DP_BREAK) {
  const { deletion_id } = await (await post(`accounts/${shop}/delete`, { confirm: "shop.counter@example.org" })).json();
  execFileSync("bash", [E.DP_BREAK, shop]);
  await post(`deletions/${deletion_id}/run`, {});
  await both("22-progress-failed-for-real", "deletions/" + deletion_id, async (p) => {
    await sees(p, "It stopped at");
    await sees(p, "The server had an error.");
    await sees(p, "next after");
    await sees(p, "waiting longer after each failure");
    if (await p.getByText("continues every 10 minutes").count()) throw new Error("still says every 10 minutes");
  });
}

await browser.close();
console.log(`== ${pass} passed, ${fail} failed`);
process.exit(fail ? 1 : 0);
