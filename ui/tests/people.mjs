// The administrator's pages about people after the usability review, with 300 people, at 360, 768 and 1280 px and by
// keyboard. Driven by agent/scripts/e2e-people.sh.
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { chromium } from "playwright";
import { pic } from "./icons.mjs";

const E = process.env;
const need = (k) => E[k] ?? (console.error("missing env " + k), process.exit(2));
const SERVER = need("PP_SERVER"), SHOTS = need("PP_SHOTS");
let pass = 0, fail = 0;
async function step(name, fn) {
  // PP_ONLY=<pattern over step names> runs just those, while working on one
  if (E.PP_ONLY && !new RegExp(E.PP_ONLY).test(name)) return;
  try {
    const why = await fn();
    if (why) throw new Error(why);
    pass++;
    console.log("  PASS: " + name);
  } catch (e) {
    fail++;
    await cur?.screenshot({ path: path.join(SHOTS, "..", `failed-${fail}.png`) }).catch(() => {});
    console.log("  FAIL: " + name + " -- " + String(e.message ?? e).split("\n").slice(0, 4).join(" | "));
  }
}
const must = (ok, why) => {
  if (!ok) throw new Error(why);
};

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

const send = async (method, url, body, as = "dev@localhost") => {
  const r = await fetch(SERVER + url, { method, headers: { "X-Dev-Email": as, "Content-Type": "application/json", Origin: SERVER }, body: body && JSON.stringify(body) });
  const j = await r.json();
  if (!r.ok) throw new Error(`${method} ${url}: ${r.status} ${j.error}`);
  return j;
};
const admin = (method, url, body) => send(method, "/app/api/admin/" + url, body);
const id = (kind, a) => `01J${kind}${String(a).padStart(14, "0")}00000000`;
const acc = (a) => id("A", a);

let cur = null; // the page in use, for a picture of a failed step
const browser = await chromium.launch({ executablePath: findChromium(), args: ["--no-sandbox"] });
const errors = [];

async function session(width) {
  const ctx = await browser.newContext({ viewport: { width, height: 800 }, timezoneId: "Europe/Oslo" });
  const page = await ctx.newPage();
  page.setDefaultTimeout(60_000);
  cur = page;
  page.on("pageerror", (e) => errors.push(e.message));
  const settled = async () => {
    await page.waitForLoadState("networkidle");
    await page.waitForFunction(() => !document.querySelector(".admin-page .loading"));
  };
  const open = async (hash) => {
    await page.goto(SERVER + "/app/#/admin/" + hash);
    await page.reload();
    await page.locator(".admin-page h1").first().waitFor();
    await settled();
  };
  const shot = async (name, full = false) => {
    await pic(page, { path: path.join(SHOTS, `${name}-${width}.png`), fullPage: full });
    const wide = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
    must(wide <= 1, `${name}: scrolls sideways by ${wide} px`);
    if (width < 640) {
      const low = await page.evaluate(() => [...document.querySelectorAll(".admin-page .btn, dialog[open] .btn")].filter((b) => b.getClientRects().length && b.getBoundingClientRect().height < 43.5).map((b) => b.textContent.trim()));
      must(low.length === 0, `${name}: too small to touch: ${low.join(", ")}`);
    }
  };
  // a hold button, held with the Space bar
  const held = async (button) => {
    await button.focus();
    await page.keyboard.down("Space");
    await page.waitForTimeout(3300);
    await page.keyboard.up("Space");
  };
  const focused = () => page.evaluate(() => (document.activeElement === document.body ? "" : (document.activeElement?.textContent ?? "").trim() || document.activeElement?.tagName));
  const fold = async (name) => {
    const t = page.getByTestId("fold-" + name).locator(".ptoggle");
    if ((await t.getAttribute("aria-expanded")) !== "true") await t.click();
    return page.getByTestId("fold-" + name);
  };
  return { ctx, page, open, settled, shot, held, focused, fold };
}

const WIDTHS = [1280, 768, 360];
let groupNo = 0;
for (const [w, width] of WIDTHS.entries()) {
  const s = await session(width);
  const { ctx, page, open, settled, shot, held, focused, fold } = s;
  const person = w * 3; // a person with a month of versions, not used at another width
  const group = `Shop floor ${++groupNo}`;

  await step(`${width}: twelve ticked profiles stay counted on screen and go into a group made right there`, async () => {
    await open("backup/profiles");
    await page.getByLabel("Search profile, person or email").fill("Alice");
    await page.waitForFunction(() => /of 90$/.test(document.querySelector(".listfoot span")?.textContent ?? ""));
    for (let i = 0; i < 12; i++) await page.getByTestId("bk-profile").nth(i).getByRole("checkbox").check();
    const bar = page.getByTestId("bk-selbar");
    await page.getByTestId("bk-profile").nth(11).scrollIntoViewIfNeeded();
    const box = await bar.boundingBox();
    must(box && box.y >= 0 && box.y + box.height <= 800 - (width < 880 ? 50 : 0), "the bar is not on the screen: " + JSON.stringify(box));
    await bar.getByText("12 profiles selected").waitFor();
    await shot("selbar");
    await bar.getByRole("button", { name: "Put into a group…" }).click();
    const dlg = page.getByRole("dialog");
    await dlg.getByLabel("Group").selectOption("new");
    await dlg.getByLabel("Name of the group").fill(group);
    for (const k of ["keep_hourly", "keep_daily", "keep_weekly", "keep_monthly", "keep_yearly"]) await dlg.getByTestId("group-" + k).fill("0");
    await dlg.getByTestId("group-keep_last").fill("2");
    await shot("new-group");
    await dlg.getByRole("button", { name: "Make the group and put the 12 profiles in" }).click();
    await dlg.getByText(/This deletes \d+ old versions of \d+ profiles/).waitFor();
    await shot("group-warning-closed");
    await dlg.getByText(/Each keeps its newest 2 versions\. Older ones are deleted from tomorrow at \d\d:\d\d\. Until then you can cancel this/).waitFor();
    await dlg.getByText("Show which profiles").click();
    await dlg.locator("[data-testid$=profiles] li", { hasText: / of Alice .*: \d+ versions?, [\d.]+ [KMG]B/ }).first().waitFor();
    await dlg.getByText("Show which profiles").scrollIntoViewIfNeeded();
    await shot("group-warning");
    await held(dlg.getByRole("button", { name: "Hold to put 12 profiles in" }));
    await dlg.waitFor({ state: "detached" });
    must((await page.getByTestId("bk-selbar").count()) === 0, "the ticks stayed");
  });

  await step(`${width}: cancel once, and nothing on the page can bring the deletion back`, async () => {
    const g = (await admin("GET", "backup/groups?limit=200")).groups.find((x) => x.name === group);
    await open("backup/groups?g=" + g.id);
    const tile = page.getByTestId("pending-changes");
    await tile.getByText("1 change can still be cancelled").waitFor();
    must(!(await tile.getByRole("button").isVisible()), "the tile is not closed");
    await shot("pending-closed");
    await tile.locator("summary").focus();
    await page.keyboard.press("Enter");
    await tile.getByText(/Old versions are deleted from tomorrow at \d\d:\d\d\. Until then nothing extra is deleted\./).waitFor();
    await shot("pending-open");
    await tile.getByRole("button", { name: `Cancel the change to “${group}”` }).focus();
    await page.keyboard.press("Enter");
    await page.getByText(`Cancelled. The 12 profiles are out of “${group}” again and keep their earlier settings.`).waitFor();
    await page.getByTestId("cancelled-change").getByText(`Cancelled: the change to “${group}”. Nothing is deleted because of it.`).waitFor();
    await settled();
    must((await focused()) !== "", "the focus is on the page itself after cancelling");
    must((await page.getByTestId("pending-changes").count()) === 0, "something can still be cancelled");
    const here = page.locator(".admin-page"); // the menu has its own "Hold to sign out"
    must((await here.getByRole("button", { name: /Cancel/ }).count()) === 0, "a button called Cancel is left");
    must((await here.getByRole("button", { name: /^Hold/ }).count()) === 0, "a hold button is left");
    await shot("cancelled");
    for (const where of ["backup/profiles", "backup/default", "backup/groups"]) {
      await open(where);
      must((await page.locator(".admin-page").getByRole("button", { name: /Cancel/ }).count()) === 0, where + " offers Cancel");
    }
    const left = (await admin("GET", "backup/changes")).changes;
    must(left.every((c) => !c.can_cancel), "the server offers: " + JSON.stringify(left));
    must((await admin("GET", "backup/groups/" + g.id)).profiles === 0, "profiles are still in the group");
  });

  await step(`${width}: a person's page is closed cards with the fact outside, opened by keyboard, and names the tab`, async () => {
    await open("accounts/" + acc(person));
    must((await page.locator(".fold .ptoggle[aria-expanded=true]").count()) === 0, "a card is open");
    const name = await page.locator(".admin-page h1").innerText();
    must((await page.title()) === `${name}, Accounts, foxsync`, "title: " + (await page.title()));
    for (const [c, fact] of [["emails", "Email addresses (1)"], ["storage", "of 20 GB"], ["computers", "Computers (0)"], ["profiles", "Profiles (3)"], ["group", "none"], ["more", "updates, keys, merge, id"], ["delete", "Delete account"]])
      await page.getByTestId("fold-" + c).getByText(fact, { exact: false }).first().waitFor();
    must(!(await page.getByText(acc(person)).isVisible()), "the id is outside");
    await shot("person", true);
    const t = page.getByTestId("fold-emails").locator(".ptoggle");
    await t.focus();
    await page.keyboard.press("Enter");
    await page.getByLabel("Email address to add").waitFor();
    must((await t.getAttribute("aria-expanded")) === "true", "not said to be open");
  });

  await step(`${width}: Save limit is grey until the number differs, Enter saves, and the lowered limit can be cancelled there`, async () => {
    const card = await fold("storage");
    const save = card.getByRole("button", { name: "Save limit" });
    must(await save.isDisabled(), "Save limit can be pressed with nothing typed");
    must((await card.getByRole("button", { name: /Back to the default/ }).count()) === 0, "offers the default to who has it");
    const field = card.getByLabel("Storage limit in GB");
    await field.fill("0.05");
    await field.press("Enter");
    await card.locator(".banner.bad").waitFor();
    await shot("limit-too-small");
    await field.fill("1");
    must((await card.locator(".banner.bad").count()) === 0, "the error stays while typing");
    await field.press("Enter");
    await held(card.getByRole("button", { name: "Hold to save the limit" }));
    await card.getByTestId("quota-waiting").waitFor();
    await open("accounts/" + acc(person));
    await page.getByTestId("fold-storage").getByText("can still be cancelled").waitFor();
    const again = await fold("storage");
    await again.getByTestId("quota-waiting").getByText(/Old versions over the lower limit are deleted from tomorrow at/).waitFor();
    await again.getByRole("button", { name: "Back to the default (20 GB)" }).waitFor();
    await shot("limit-waiting");
    await again.getByRole("button", { name: "Cancel the change" }).click();
    await again.getByTestId("quota-waiting").waitFor({ state: "detached" });
    await page.getByText(/Cancelled\. “.*” has the earlier storage limit again\./).waitFor();
    must((await admin("GET", "accounts/" + acc(person))).quota_bytes === null, "the limit is still there");
  });

  await step(`${width}: name and backup group are changed on the person's page, and the keyboard comes back`, async () => {
    await open("accounts/" + acc(person + 1));
    const opener = page.getByRole("button", { name: "Change name…" });
    await opener.focus();
    await page.keyboard.press("Enter");
    await page.getByRole("dialog").getByLabel("Name").waitFor();
    await page.keyboard.press("Escape");
    await page.getByRole("dialog").waitFor({ state: "detached" });
    await page.waitForFunction(() => document.activeElement?.textContent.trim() === "Change name…", null, { timeout: 5000 });
    // at once: the dialog just closed must not take the new one with it
    await page.keyboard.press("Enter");
    const name = `Kari Example ${width}`;
    await page.getByRole("dialog").getByLabel("Name").fill(name);
    await page.keyboard.press("Enter");
    await page.getByRole("heading", { level: 1, name }).waitFor();
    const card = await fold("group");
    await card.getByRole("button", { name: "Change…" }).click();
    const dlg = page.getByRole("dialog");
    await dlg.getByLabel("Group").selectOption({ label: group });
    await shot("change-group");
    // account with versions over the group's two: the button has to be held
    await dlg.getByText(/This deletes \d+ old versions?/).waitFor();
    await held(dlg.getByRole("button", { name: "Hold to change the group" }));
    await dlg.waitFor({ state: "detached" });
    await page.getByTestId("fold-group").getByText(group).first().waitFor();
    // taken back again, so that the next width starts with nothing waiting
    for (const c of (await admin("GET", "backup/changes")).changes) if (c.can_cancel) await admin("POST", `backup/changes/${c.id}/cancel`, { accept_deletions: false });
  });

  await step(`${width}: the log finds by name what was done to a person, in local time with the zone`, async () => {
    const name = `Kari Example ${width}`;
    await admin("POST", `accounts/${acc(person + 1)}/disable`);
    await admin("POST", `accounts/${acc(person + 1)}/enable`);
    await open("audit");
    await page.getByLabel("Person (name or email)").fill(name.toLowerCase());
    const table = page.getByRole("table", { name: "Audit log" });
    for (const line of ["Account disabled", "Account enabled", "Account renamed"]) await table.getByText(line).first().waitFor();
    const time = table.locator("time").first();
    must(/^today at \d\d:\d\d/.test(await time.innerText()), "time: " + (await time.innerText()));
    must(/UTC\+0[12]:00$/.test(await time.getAttribute("title")), "tooltip: " + (await time.getAttribute("title")));
    must((await page.getByText("Account:", { exact: false }).count()) === 0, "there is still an account picker");
    await shot("audit");
    await page.locator("summary", { hasText: "Action:" }).click();
    must((await page.locator(".actionarea[open]").count()) === 0, "an area is open");
    await shot("audit-actions");
  });

  await step(`${width}: refusing a request is held, and the keyboard goes to the next one`, async () => {
    await open("signups");
    await page.getByText("People who signed in and ask for an account.").waitFor();
    const rows = page.locator("tbody tr");
    const next = await rows.nth(1).locator("strong").innerText();
    await shot("signups");
    await held(rows.nth(0).getByRole("button", { name: "Hold to refuse" }));
    await page.waitForFunction((n) => document.querySelector("tbody tr strong")?.textContent === n, next);
    await page.waitForFunction(() => document.activeElement?.closest("tbody tr") === document.querySelector("tbody tr"));
  });

  await step(`${width}: a request decided in another tab says so and leaves; Enter in the name creates the account`, async () => {
    await open("signups");
    const rows = page.locator("tbody tr");
    const first = await rows.nth(0).locator("strong").innerText();
    await admin("POST", `signups/${encodeURIComponent(first)}/deny`);
    await held(rows.nth(0).getByRole("button", { name: "Hold to refuse" }));
    await page.getByText("Somebody has already decided this request.").waitFor();
    await page.locator("tbody tr", { hasText: first }).waitFor({ state: "detached" });
    const second = await rows.nth(0).locator("strong").innerText();
    await rows.nth(0).getByRole("button", { name: "Approve as new account…" }).click();
    await page.getByRole("dialog").locator("input").press("Enter");
    await page.getByRole("dialog").waitFor({ state: "detached" });
    await page.getByText(`${second} now has a new account.`).waitFor();
  });

  await step(`${width}: an account being deleted shows only the way to the progress; a wrong address says it is gone`, async () => {
    await open("accounts/" + acc(299));
    await page.getByRole("link", { name: "See how far it is" }).waitFor();
    must((await page.locator(".fold").count()) === 0 && (await page.getByRole("button", { name: /Change name|Disable/ }).count()) === 0, "things can still be changed");
    await shot("deleting");
    await open("accounts/" + id("Z", 1));
    await page.getByText("This account no longer exists.").waitFor();
    await page.getByRole("link", { name: "Back to accounts" }).click();
    await page.getByRole("table", { name: "Accounts" }).waitFor();
    await page.getByText("Everybody who uses this server.").waitFor();
    await shot("accounts");
    await open("admins");
    await shot("admins");
  });

  await step(`${width}: revoking one's own computer from the person's page asks for a tick first`, async () => {
    await open("accounts/" + acc(298));
    const card = await fold("computers");
    await card.getByRole("button", { name: "Remove…" }).click();
    const dlg = page.getByRole("dialog");
    await dlg.getByText("This is a computer of your own account.").waitFor();
    must(await dlg.getByRole("button", { name: "Hold to remove" }).isDisabled(), "can be held without the tick");
    await shot("revoke-own");
    await dlg.getByRole("checkbox").check();
    must(await dlg.getByRole("button", { name: "Hold to remove" }).isEnabled(), "still grey with the tick");
    await dlg.getByRole("button", { name: "Cancel" }).click();
  });
  await step(`${width}: the backup pages read as sentences`, async () => {
    await open("backup/default");
    await page.getByLabel("Then one an hour, for").waitFor();
    must(!/\d+ \/ \d+ \/ \d+/.test(await page.locator(".admin-page").innerText()), "the row of numbers is there");
    await shot("default", true);
  });
  await ctx.close();
}

await browser.close();
await step("no page raised an error", async () => errors.join("; "));
console.log(`== ${pass} passed, ${fail} failed`);
process.exit(fail ? 1 : 0);
