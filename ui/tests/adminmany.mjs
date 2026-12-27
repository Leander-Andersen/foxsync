// Accounts, sign-up requests and the audit log with 300 accounts, at 360, 768 and 1280 px. Driven by
// agent/scripts/e2e-adminmany.sh, which puts the made-up data into the local database.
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

/** No sideways scrolling, no table head on two lines, nothing sticking out of its box. */
const layout = (page) =>
  page.evaluate(() => {
    const out = [];
    const wide = document.documentElement.scrollWidth - window.innerWidth;
    if (wide > 1) out.push(`scrolls sideways by ${wide} px`);
    for (const c of document.querySelectorAll(".card.wide")) if (c.scrollWidth - c.clientWidth > 1) out.push(`a table is ${c.scrollWidth - c.clientWidth} px wider than its card`);
    for (const b of document.querySelectorAll(".picker-results button")) if (b.scrollWidth - b.clientWidth > 1) out.push("a picker result sticks out of its button");
    for (const a of document.querySelectorAll(".admin-nav a")) if (a.offsetParent !== null && a.getBoundingClientRect().height > 40) out.push("menu entry on two lines: " + a.textContent);
    for (const th of document.querySelectorAll("th")) if (th.offsetParent !== null && th.getBoundingClientRect().height > 44) out.push("head on two lines: " + th.textContent);
    return out.join("; ");
  });

// the cards on a person's page are closed: open them all
const openCards = async (page) => {
  await page.locator(".fold .ptoggle").first().waitFor();
  for (const t of await page.locator(".fold .ptoggle").all()) if ((await t.getAttribute("aria-expanded")) !== "true") await t.click();
};
const browser = await chromium.launch({ executablePath: findChromium(), args: ["--no-sandbox"] });
for (const width of [360, 768, 1280]) {
  const ctx = await browser.newContext({ viewport: { width, height: 900 } });
  const page = await ctx.newPage();
  page.setDefaultTimeout(20_000);
  const errors = [];
  page.on("pageerror", (e) => errors.push(e.message));
  const settled = async () => {
    await page.waitForTimeout(400); // the search waits 250 ms after typing
    await page.waitForLoadState("networkidle");
    await page.waitForFunction(() => !document.querySelector(".admin-page .loading, .admin-page .spin"));
  };
  const open = async (hash) => {
    await page.goto(SERVER + "/app/#/admin/" + hash);
    await page.locator(".admin-page h1").first().waitFor();
    await settled();
  };
  const shot = (name, full = false) => page.screenshot({ path: path.join(SHOTS, `${name}-${width}.png`), fullPage: full });
  const rows = (label) => page.getByRole("table", { name: label }).locator("tbody tr");
  const must = (cond, what) => {
    if (!cond) throw new Error(what);
  };
  const run = (name, fn) =>
    step(`${width}px ${name}`, async () => {
      await fn();
      must(errors.length === 0, "page errors: " + errors.join(", "));
      return layout(page);
    });

  await run("accounts: 50 of 300, then 100", async () => {
    await open("accounts");
    must((await rows("Accounts").count()) === 50, "rows " + (await rows("Accounts").count()));
    await page.getByText("50 of 300", { exact: true }).waitFor();
    await shot("accounts");
    await page.getByRole("button", { name: "Show 50 more" }).click();
    await page.getByText("100 of 300", { exact: true }).waitFor();
  });
  await run("accounts: search, state and sort are kept in the address, also after back and reload", async () => {
    await open("accounts");
    await page.getByLabel("Search name or email").fill("østby");
    await settled();
    await page.getByLabel("State").selectOption("disabled");
    await page.getByLabel("Sort by").selectOption("storage");
    await settled();
    const n = await rows("Accounts").count();
    must(n > 0 && n < 20, "rows " + n);
    await shot("accounts-filtered", true);
    await page.waitForFunction(() => /q=%C3%B8stby/i.test(location.hash) && location.hash.includes("state=disabled") && location.hash.includes("sort=storage"));
    await rows("Accounts").first().locator("a.stretch").click();
    await page.locator('section[aria-label="Emails"]').waitFor();
    await settled();
    await page.goBack();
    await page.getByRole("table", { name: "Accounts" }).waitFor();
    await page.reload();
    await settled();
    must((await page.getByLabel("Search name or email").inputValue()) === "østby", "search lost");
    must((await rows("Accounts").count()) === n, "filter lost");
  });
  await run("accounts: second address, long address, nothing found", async () => {
    await open("accounts?q=second6%40");
    must((await rows("Accounts").count()) === 1, "second address");
    await open("accounts?q=remarkably");
    await shot("accounts-long", true);
    await open("accounts?q=nobody-like-this");
    await page.getByText("No account matches").waitFor();
    await shot("accounts-none");
    await page.getByRole("button", { name: "Show all accounts" }).click();
    await page.getByText("50 of 300", { exact: true }).waitFor();
  });
  await run("accounts: named by the address, shown once; sign-up buttons side by side", async () => {
    await open("accounts?q=named.by.address");
    const row = rows("Accounts").first();
    const t = await row.innerText();
    must(t.match(/adam\.named\.by\.address\d+@/g)?.length === 1, "the address is there " + t);
    await shot("accounts-by-address");
    const oneLine = (cell) => cell.evaluate((e) => new Set([...e.querySelector(".email").getClientRects()].map((r) => Math.round(r.top))).size === 1);
    if (width === 1280) must(await oneLine(row.locator("td").first()), "the address wraps in the accounts list");
    await open("signups");
    if (width === 1280) {
      must(await oneLine(rows("Sign-up requests").first().locator("td").first()), "the address wraps in the sign-up list");
      const tops = await rows("Sign-up requests").first().getByRole("button").evaluateAll((l) => l.map((b) => Math.round(b.getBoundingClientRect().top)));
      must(tops.length === 3 && new Set(tops).size === 1, "buttons on " + new Set(tops).size + " lines");
    }
  });
  await run("accounts: by keyboard", async () => {
    await open("accounts");
    const search = page.getByLabel("Search name or email");
    await search.focus();
    await page.keyboard.type("Kari Example 0");
    await settled();
    for (let i = 0; i < 8; i++) {
      await page.keyboard.press("Tab");
      if (await page.evaluate(() => document.activeElement?.matches("a.stretch"))) break;
    }
    await page.keyboard.press("Enter");
    await page.waitForFunction(() => location.hash.startsWith("#/admin/accounts/"));
  });
  await run("accounts: a server error says what to do, and trying again works", async () => {
    await page.route("**/app/api/admin/accounts?*", (r) => r.fulfill({ status: 500, contentType: "application/json", body: '{"error":"internal"}' }));
    await page.goto(SERVER + "/app/#/admin/accounts?q=per");
    await page.getByText("The accounts could not be loaded").waitFor();
    await shot("accounts-error");
    await page.unroute("**/app/api/admin/accounts?*");
    await page.getByRole("button", { name: "Try again" }).click();
    await page.getByRole("table", { name: "Accounts" }).waitFor();
  });
  await run("account page and the merge picker", async () => {
    await open("accounts?q=person1%40");
    await rows("Accounts").first().locator("a.stretch").click();
    await page.locator('section[aria-label="Emails"]').waitFor();
    await settled();
    await shot("account", true);
    await openCards(page);
    await page.getByRole("button", { name: /Merge another account/ }).click();
    const d = page.getByRole("dialog");
    await d.getByLabel("Find an account").fill("Østby");
    await d.locator(".picker-results button").first().waitFor();
    must((await d.locator(".picker-results button").count()) <= 10, "too many results");
    await d.locator(".picker-results button").first().click();
    await d.getByRole("button", { name: "Choose another" }).waitFor();
    await shot("merge");
    await d.getByRole("button", { name: "Cancel" }).click();
    await page.getByRole("link", { name: "What happened" }).click();
    await page.getByRole("table", { name: "Audit log" }).waitFor();
    await page.getByRole("button", { name: "Any account" }).waitFor();
  });
  await run("sign-up requests: the number in the menu, paging, search, approve into an account", async () => {
    await open("signups");
    await page.getByText("50 of 70", { exact: true }).waitFor();
    if (width >= 880) await page.getByRole("navigation", { name: "Administration" }).getByText("70", { exact: true }).waitFor();
    else must((await page.getByRole("combobox", { name: "Section" }).locator("option", { hasText: "Sign-up requests (70 waiting)" }).count()) === 1, "no count in the select");
    await shot("signups");
    await page.getByLabel("Search email").fill("number69@");
    await settled();
    must((await rows("Sign-up requests").count()) === 1, "search");
    await page.getByRole("button", { name: /Attach to existing/ }).click();
    const d = page.getByRole("dialog");
    must(await d.getByRole("button", { name: "Attach email" }).isDisabled(), "attach enabled without an account");
    await d.getByLabel("Find an account").fill("Kari");
    await settled();
    await d.locator(".picker-results button", { hasText: "Kari" }).first().waitFor();
    must((await layout(page)) === "", await layout(page));
    await shot("signups-attach");
    await d.getByLabel("Find an account").fill("named.by.address");
    await settled();
    must((await layout(page)) === "", await layout(page));
    await d.getByRole("button", { name: "Cancel" }).click();
  });
  await run("audit: 90 days to start with, words and names", async () => {
    await open("audit");
    await page.getByText("Showing the last 90 days.").waitFor();
    must((await rows("Audit log").count()) === 50, "rows");
    const t = await page.getByRole("table", { name: "Audit log" }).innerText();
    for (const want of ["Storage limit changed", "default → 40 GB", "Accounts merged", "2 addresses, 1 computer, 3 profiles moved", "by an administrator", "Computer DESKTOP", "something.from_before", "from a computer"]) must(t.includes(want), "no " + want);
    must(!t.includes('"quota_bytes"') && !t.includes("signup.approve"), "raw text in the table");
    must(!/[0-9A-HJKMNP-TV-Z]{26}/.test(t), "an id is shown: " + t.match(/.{0,40}[0-9A-HJKMNP-TV-Z]{26}.{0,20}/)?.[0]);
    await shot("audit");
    await rows("Audit log").first().getByText("Details").click();
    await shot("audit-details");
  });
  await run("audit: filters combine, stay in the address, and clear", async () => {
    await open("audit");
    const count = async () => (await page.locator(".listfoot span").first().innerText()).replace(/\s+/g, " ");
    const recent = await count();
    await page.getByRole("button", { name: "Show all time" }).click();
    await page.getByText("Showing all time.").waitFor();
    await settled();
    must((await count()) !== recent, "all time shows no more: " + recent);
    await page.locator("summary", { hasText: "Action:" }).click();
    await page.locator(".actionarea summary", { hasText: "Accounts" }).click();
    await page.getByRole("checkbox", { name: "Storage limit changed" }).check();
    await page.locator(".actionarea summary", { hasText: "Updates" }).click();
    await page.getByRole("checkbox", { name: "All of Updates" }).check(); // a whole area
    await settled();
    await shot("audit-actions", true);
    await page.locator("summary", { hasText: "Action:" }).click();
    await page.getByLabel("Person (name or email)").fill("dev@");
    await settled();
    const t = await page.getByRole("table", { name: "Audit log" }).innerText();
    must(t.includes("Storage limit changed") && t.includes("Update version set") && !t.includes("Accounts merged"), "wrong lines");
    await page.reload();
    await settled();
    must((await page.getByLabel("Person (name or email)").inputValue()) === "dev@", "person lost");
    must((await page.getByLabel("Time").inputValue()) === "all", "time lost");
    await page.getByRole("button", { name: "Clear filters" }).click();
    await page.getByText("Showing the last 90 days.").waitFor();
    await settled();
    // a name in a line narrows the log to it
    await rows("Audit log").first().locator("button.linklike").last().click();
    await page.getByRole("button", { name: "Clear filters" }).waitFor();
    await settled();
    must((await rows("Audit log").count()) > 0, "nothing after clicking a name");
    await page.getByRole("button", { name: "Clear filters" }).click();
    await page.getByLabel("Time").selectOption("dates");
    await page.getByLabel("From", { exact: true }).fill("2001-01-01");
    await page.getByLabel("To", { exact: true }).fill("2001-01-02");
    await settled();
    await page.getByText("No line matches").waitFor();
    await shot("audit-none", true);
  });
  await ctx.close();
}
await browser.close();
console.log(`== ${pass} passed, ${fail} failed`);
process.exit(fail ? 1 : 0);
