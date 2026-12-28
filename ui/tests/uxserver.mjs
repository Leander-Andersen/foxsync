// The administrator's pages after the usability review (agent/scripts/e2e-uxserver.sh). UX_PART=empty: a new server
// without SETTINGS_KEY; UX_PART=full: 300 people, their computers and a key. Screenshots at 360, 768 and 1280 px.
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { chromium } from "playwright";
import { pic } from "./icons.mjs";

const E = process.env;
const need = (k) => E[k] ?? (console.error("missing env " + k), process.exit(2));
const SERVER = need("UX_SERVER"), SHOTS = need("UX_SHOTS"), PART = need("UX_PART");
let pass = 0, fail = 0;
async function step(name, fn) {
  try {
    const why = await fn();
    if (why) (fail++, console.log(`  FAIL: ${name} -- ${why}`));
    else (pass++, console.log("  PASS: " + name));
  } catch (e) {
    fail++;
    console.log(`  FAIL: ${name} -- ${String(e.message ?? e).split("\n").slice(0, 6).join(" | ")}`);
  }
}
const expect = (c, m) => {
  if (!c) throw new Error(m);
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
const browser = await chromium.launch({ executablePath: findChromium(), args: ["--no-sandbox"] });
const errors = [];
async function open(width, hash, mocks = {}) {
  const ctx = await browser.newContext({ viewport: { width, height: 900 } });
  await ctx.grantPermissions(["clipboard-read", "clipboard-write"], { origin: SERVER });
  const page = await ctx.newPage();
  page.setDefaultTimeout(20_000);
  page.on("pageerror", (e) => errors.push(e.message));
  page.sent = [];
  page.on("request", (r) => page.sent.push({ method: r.method(), url: r.url(), body: r.postData() ?? "" }));
  for (const [url, handler] of Object.entries(mocks)) await page.route(url, handler);
  await go(page, hash);
  return page;
}
async function go(page, hash) {
  await page.goto("about:blank");
  await page.goto(SERVER + "/app/#/" + hash);
  await settled(page);
}
async function settled(page) {
  await page.locator("h1").first().waitFor();
  await page.waitForLoadState("networkidle");
  await page.waitForFunction(() => !document.querySelector(".main .loading"));
}
/** a picture at the three widths; nothing may scroll the page or an open dialog sideways */
async function shots(page, name) {
  const before = page.viewportSize();
  for (const width of [360, 768, 1280]) {
    await page.setViewportSize({ width, height: 900 });
    const dialog = await page.locator("dialog[open]").count();
    await pic(page, { path: path.join(SHOTS, `${name}-${width}.png`), fullPage: !dialog });
    const wide = await page.evaluate(() => {
      const d = document.querySelector("dialog[open]");
      return Math.max(document.documentElement.scrollWidth - window.innerWidth, d ? d.scrollWidth - d.clientWidth : 0);
    });
    expect(wide <= 1, `${name} scrolls sideways by ${wide} px at ${width}`);
  }
  await page.setViewportSize(before);
}
/** holds Space on the button for as long as a HoldButton wants */
const hold = async (page, button) => {
  await button.focus();
  await page.keyboard.down("Space");
  await page.waitForTimeout(3300);
  await page.keyboard.up("Space");
};
const api = async (method, url, body) => {
  const r = await fetch(SERVER + url, { method, headers: { "content-type": "application/json", origin: SERVER }, body: body && JSON.stringify(body) });
  return r.json();
};
const dialog = (page) => page.locator("dialog[open]");
const text = (page) => page.locator(".main").innerText();

if (PART === "empty") {
  const page = await open(1280, "");
  await step("an administrator without an account makes their own, not asks themselves", async () => {
    await page.getByRole("heading", { name: "Make your account", level: 1 }).waitFor();
    const t = await text(page);
    expect(t.includes("You are the administrator of this server. Make your own account to sync your browser."), t);
    expect(!/Ask the administrators/.test(t), "still told to ask");
    await page.getByRole("link", { name: "inviting people" }).waitFor();
    await shots(page, "first-admin");
    await page.getByRole("button", { name: "Make my account" }).press("Enter");
    await page.getByText("Your account is ready.").waitFor();
    const s = await api("GET", "/app/api/session");
    expect(s.account, "no account: " + JSON.stringify(s));
  });
  await step("mail without SETTINGS_KEY: a key is made here, never sent, and checking says it is not there yet", async () => {
    await go(page, "admin/mail");
    const box = page.getByTestId("key-setup");
    await box.getByRole("heading", { name: "One thing is missing before mail can be set up" }).waitFor();
    await box.getByRole("button", { name: "Make a key" }).press("Enter");
    const key = await box.getByTestId("new-key").inputValue();
    expect(Buffer.from(key, "base64").length === 32 && /^[A-Za-z0-9+/]{43}=$/.test(key), "not 32 bytes of base64: " + key);
    await box.getByRole("button", { name: "Copy the key" }).click();
    expect((await page.evaluate(() => navigator.clipboard.readText())) === key, "Copy does not copy the key");
    const link = box.getByRole("link", { name: "Cloudflare dashboard" });
    expect((await link.getAttribute("href")).startsWith("https://dash.cloudflare.com/"), "link");
    for (const word of ["Workers & Pages", "Settings", "Variables and Secrets", "Add", "Secret", "Deploy"]) expect((await box.innerText()).includes(word), "no " + word);
    await box.getByRole("button", { name: "Check again" }).click();
    await box.getByText("The key is not there yet.").waitFor();
    expect((await box.getByTestId("new-key").inputValue()) === key, "the key changed");
    expect(!page.sent.some((r) => (r.url + r.body).includes(key) || (r.url + r.body).includes(encodeURIComponent(key))), "the key was sent");
    const stored = await page.evaluate(() => JSON.stringify([{ ...localStorage }, { ...sessionStorage }, document.cookie]));
    expect(!stored.includes(key), "the key was stored");
    await shots(page, "mail-no-key");
  });
  await step("computers: blocking is set up from the list, by the same steps", async () => {
    await go(page, "admin/devices");
    await page.getByText("No computers yet. A computer appears here when somebody connects it.").waitFor();
    await page.getByText("Computers cannot be blocked yet").waitFor();
    await shots(page, "devices-empty");
    await page.getByRole("link", { name: "Set up blocking" }).press("Enter");
    await page.getByRole("heading", { name: "Set up blocking", level: 1 }).waitFor();
    await page.getByRole("button", { name: "Make a key" }).waitFor();
    await shots(page, "blocking-setup");
  });
  await page.context().close();
}

if (PART === "full") {
  const PUB = "age1" + "q".repeat(58);
  const asked = [];
  for (const name of ["KARIS-NEW-PC", "OLA-LAPTOP"]) asked.push(await api("POST", "/api/enroll/start", { name, pubkey: PUB }));

  const page = await open(1280, "admin/enrollments");
  await step("computers waiting: whose they will be is impossible to miss", async () => {
    await page.getByRole("table", { name: "Computers waiting for approval" }).waitFor();
    const t = await text(page);
    expect(t.includes("Computers that wait for approval. Each person approves their own computer, signed in with their own address."), t);
    expect(t.includes(`Somebody else's computer? Ask them to open ${SERVER}/app/#/enroll, sign in and type the code. If you approve it, it joins your account, not theirs.`), t);
    await page.getByRole("button", { name: "Copy address" }).click();
    expect((await page.evaluate(() => navigator.clipboard.readText())) === SERVER + "/app/#/enroll", "address");
    expect((await page.title()) === "Computers waiting for approval, foxsync", "tab: " + (await page.title()));
    await shots(page, "codes");
    await page.locator("tr", { hasText: "KARIS-NEW-PC" }).getByRole("link", { name: "This is my computer…" }).press("Enter");
    await page.getByText("This connects KARIS-NEW-PC to your own account, dev@localhost.").waitFor();
    await page.getByRole("button", { name: "Yes, connect it to my account" }).waitFor();
    await shots(page, "approve");
  });

  await step("devices: rows open the computer, no buttons in the list, words for what can be blocked", async () => {
    await go(page, "admin/devices");
    const table = page.getByRole("table", { name: "Computers" });
    await table.waitFor();
    expect((await table.getByRole("button").count()) === 0, "buttons in the list");
    expect(!(await table.innerText()).includes("Hardware id"), "the hardware column is there");
    await page.getByRole("combobox", { name: "Can be blocked" }).waitFor();
    expect((await page.getByRole("combobox", { name: "State" }).locator("option").allInnerTexts()).includes("Looks like a blocked computer"), "state words");
    await shots(page, "devices");
  });
  await step("removing: what happens and what stays; your own computer asks for a tick", async () => {
    await go(page, "admin/devices/01SEEDDEV00000000000000ADM");
    await page.getByRole("button", { name: "Remove…" }).press("Enter");
    const d = dialog(page);
    await d.getByText("ADMIN-LAPTOP stops syncing at once. The bookmarks and passwords already on it stay there. Lost or stolen? Change the passwords saved in its browser, and block it too.").waitFor();
    expect(!(await d.innerText()).includes("disconnected"), "reads as done already");
    expect(await d.getByRole("button", { name: "Hold to remove" }).isDisabled(), "can be held without the tick");
    await d.getByRole("checkbox", { name: /This is a computer of your own account\. It may be the one you are using now\./ }).check();
    expect(await d.getByRole("button", { name: "Hold to remove" }).isEnabled(), "still off");
    await shots(page, "remove-own");
    await page.keyboard.press("Escape");
    await go(page, "admin/devices/01SEEDDEV00000000000000001");
    await page.getByRole("button", { name: "Remove…" }).click();
    expect((await dialog(page).getByRole("checkbox").count()) === 0, "a tick for another person's computer");
    await page.keyboard.press("Escape");
    expect((await page.title()) === "DESKTOP-001, Computers, foxsync", "tab: " + (await page.title()));
  });

  // ---- updates: the versions on the server are made up here, what the page asks for is noted ----
  const state = (over = {}) => ({
    target: { version: "0.13.0", rollback: false, source: "default", stale: false },
    channels: { main: "0.13.0", beta: "0.13.1-b.1" },
    server_channel: "main",
    stored: null,
    default_version: "0.13.0",
    available: ["0.13.1-b.1", "0.13.0", "0.12.0"].map((v) => ({ version: v, plain: !v.includes("-"), min_version: "0.11.0", published_at: "2026-12-01T00:00:00Z" })),
    devices_by_version: [{ version: "0.13.0", count: 337 }, { version: "0.12.0", count: 25 }],
    devices_following: 360,
    commit_floor: { main: "0.12.0", beta: "0.13.1-b.1", main_default: "0.12.0", main_chosen: null, main_options: ["0.13.0", "0.12.0", "0.11.0"] },
    ...over,
  });
  let now = state();
  const writes = [];
  const mocks = {
    "**/app/api/admin/update-target": (r) => {
      if (r.request().method() === "GET") return r.fulfill({ json: now });
      writes.push(r.request().method() + " target " + (r.request().postData() ?? ""));
      return r.fulfill({ json: { ok: true } });
    },
    "**/app/api/admin/update-channel": (r) => (writes.push("channel " + r.request().postData()), r.fulfill({ json: { ok: true } })),
    "**/app/api/admin/min-main-version": (r) => (writes.push("floor " + r.request().postData()), r.fulfill({ json: { ok: true } })),
  };
  const up = await open(1280, "admin/updates", mocks);
  await step("updates: one tile says what everybody gets, the rest is closed", async () => {
    const t = await text(up);
    expect(t.includes("Which version of foxsync the computers use. Normally you change nothing here: new versions install by themselves."), t);
    expect(t.includes("Everybody gets: finished versions (now 0.13.0). 337 of 362 computers have it."), t);
    expect(!/channel|beta\b|floor|\bmain\b/i.test(t), "programmer's words: " + t);
    expect((await up.locator(".admin-page details[open]").count()) === 0, "a tile is open");
    await shots(up, "updates");
  });
  await step("updates: locking says how many, needs the hold, and nothing happens before", async () => {
    await up.getByTestId("update-change").press("Enter");
    const d = dialog(up);
    await d.getByTestId("choice-lock").check();
    await d.getByTestId("target-pick").selectOption("0.12.0");
    await d.getByText("Lock all 362 computers to 0.12.0?").waitFor();
    expect((await d.innerText()).includes("337 run a newer version and stay on it. New updates stop for everybody until you remove the lock."), await d.innerText());
    await shots(up, "updates-lock");
    await d.getByRole("button", { name: "Hold to lock" }).click();
    await up.waitForTimeout(500);
    expect(writes.length === 0, "a click did it: " + writes);
    await d.getByTestId("target-rollback").check();
    await d.getByText("Take all 362 computers to 0.12.0?").waitFor();
    await d.getByRole("button", { name: "Hold to roll back" }).waitFor();
    await d.getByTestId("target-rollback").uncheck();
    await hold(up, d.getByRole("button", { name: "Hold to lock" }));
    await d.waitFor({ state: "detached" });
    expect(writes.join() === 'PUT target {"version":"0.12.0","rollback":false}', writes.join());
  });
  await step("updates: test versions for everybody says how many and needs the hold", async () => {
    writes.length = 0;
    await up.getByTestId("update-change").click();
    const d = dialog(up);
    await d.getByTestId("choice-beta").check();
    expect((await d.innerText()).includes("Give everybody test versions? 360 computers install 0.13.1-b.1, which is not finished."), await d.innerText());
    await shots(up, "updates-test");
    await hold(up, d.getByRole("button", { name: "Hold to switch to test versions" }));
    await d.waitFor({ state: "detached" });
    expect(writes.join() === 'channel {"channel":"beta"}', writes.join());
  });
  await step("updates: a new oldest version asks first and says how many it stops", async () => {
    writes.length = 0;
    now = state({ commit_floor: { main: "0.12.0", beta: null, main_default: "0.12.0", main_chosen: null, main_options: ["0.13.0", "0.12.0", "0.11.0"] } });
    await go(up, "admin/updates");
    await up.locator("summary", { hasText: "Oldest version that may upload" }).click();
    await up.getByTestId("min-main-pick").selectOption("0.11.0");
    await dialog(up).getByText("No computer runs anything older").waitFor();
    expect(writes.length === 0, "done before agreeing");
    await dialog(up).getByRole("button", { name: "Allow it" }).click();
    await dialog(up).waitFor({ state: "detached" });
    expect(writes.join() === 'floor {"version":"0.11.0"}', writes.join());
    writes.length = 0;
    now = state({ commit_floor: { main: "0.11.0", beta: null, main_default: "0.12.0", main_chosen: "0.11.0", main_options: ["0.13.0", "0.12.0", "0.11.0"] }, devices_by_version: [{ version: "0.13.0", count: 337 }, { version: "0.11.0", count: 25 }] });
    await go(up, "admin/updates");
    await up.locator("summary", { hasText: "Oldest version that may upload" }).click();
    await up.getByTestId("min-main-pick").selectOption("");
    await dialog(up).getByText("25 computers run something older and cannot upload changes until they update.").waitFor();
    const off = await dialog(up).evaluate((d) => {
      const r = d.getBoundingClientRect();
      return Math.abs(r.left + r.width / 2 - innerWidth / 2) + Math.abs(r.top + r.height / 2 - innerHeight / 2);
    });
    expect(off < 24, "the dialog is not in the middle: off by " + off);
    await shots(up, "updates-floor");
    await hold(up, dialog(up).getByRole("button", { name: "Hold to require it" }));
    await dialog(up).waitFor({ state: "detached" });
    expect(writes.join() === 'floor {"version":null}', writes.join());
  });
  await step("updates: after a lock, newer computers are said to stay, and the versions are all there", async () => {
    now = state({ target: { version: "0.12.0", rollback: false, source: "set", stale: false }, stored: { version: "0.12.0", rollback: false } });
    await go(up, "admin/updates");
    await up.getByText("Computers by version").click();
    expect((await up.getByTestId("by-version").innerText()).includes("newer than the chosen version, stays as it is"), await up.getByTestId("by-version").innerText());
    await up.getByText("All versions").click();
    expect((await up.getByTestId("published-versions").innerText()).includes("0.13.1-b.1"), "no versions");
    await shots(up, "updates-locked");
  });
  await up.context().close();

  // ---- mail and invitations, against the real server ----
  await step("mail: with the key there, checking again says so", async () => {
    await go(page, "admin/mail");
    await page.getByRole("form", { name: "Mail settings" }).waitFor();
    expect((await page.getByTestId("key-setup").count()) === 0, "still asks for a key");
    const k = await api("GET", "/app/api/admin/settings-key");
    expect(k.state === "ok", JSON.stringify(k));
    await page.getByText("(try this first)").waitFor();
  });
  await api("PUT", "/app/api/admin/mail", { host: "smtp.mail.example", port: 465, username: "foxsync@example.org", password: "made up", from_name: "foxsync", from_address: "foxsync@example.org", per_hour: 100 });
  await step("invitations: untested mail is said before inviting, and the list step after", async () => {
    await go(page, "admin/invites");
    await page.getByText("Mail has not been tested yet.").waitFor();
    await page.getByRole("button", { name: "Invite one person" }).press("Enter");
    await page.waitForFunction(() => location.hash === "#/admin/invites/new");
    await page.getByRole("checkbox", { name: "Send the invitation mail" }).uncheck();
    await page.getByRole("textbox", { name: "Email address" }).fill("new.person@example.org");
    await page.keyboard.press("Enter");
    const stepBox = page.getByTestId("list-step");
    await stepBox.getByText("Add this address to the login list at Cloudflare, or the person is turned away.").waitFor();
    await stepBox.getByRole("button", { name: "Copy the address" }).click();
    expect((await page.evaluate(() => navigator.clipboard.readText())) === "new.person@example.org", "copy");
    await stepBox.getByRole("link", { name: "Open Cloudflare" }).waitFor();
    await page.getByRole("heading", { name: "Who may open the sign-in page" }).waitFor();
    await shots(page, "invite-one");
    await page.goBack();
    await page.getByRole("button", { name: "Invite one person" }).waitFor();
    await page.waitForFunction(() => location.hash.split("?")[0] === "#/admin/invites");
  });
  await step("invitations: who has not got the mail, in one line, a filter and the addresses", async () => {
    await api("POST", "/app/api/admin/invites", { people: ["a", "b", "c"].map((x) => ({ email: `waits-${x}@example.org` })), send_mail: false });
    await go(page, "admin/invites");
    const line = page.getByTestId("unmailed");
    await line.getByText("4 invited: 0 sent, 0 failed, 4 not sent.").waitFor();
    await line.getByRole("button", { name: "Show the 4 without mail" }).click();
    await page.waitForFunction(() => location.hash.includes("state=unmailed") && document.querySelectorAll('[data-testid="invite-row"]').length === 4);
    expect((await page.getByLabel("State").locator("option").nth(1).innerText()) === "Has not got the mail", "not the first choice");
    await line.getByRole("button", { name: "Copy their addresses" }).click();
    const box = page.getByRole("textbox", { name: "Addresses without mail" });
    await box.waitFor();
    expect((await box.inputValue()).split("\n").length === 4, await box.inputValue());
    await shots(page, "invites-unmailed");
  });

  const csv = path.join(SHOTS, "people-made-up.csv");
  // the column of addresses has a name the reader does not know
  fs.writeFileSync(csv, "Navn;Kontakt\n" + Array.from({ length: 300 }, (_, i) => `Guest Number ${i};guest.number${i}@example.org`).join("\n") + "\nFeil Adresse;feil.adresse(at)example.org\nPerson One;person1@example.org\n");
  await step("a file: own address, unknown column taken, wrong address shown, one is said as one", async () => {
    await go(page, "admin/invites");
    await page.getByRole("button", { name: "Invite from a file" }).press("Enter");
    await page.waitForFunction(() => location.hash === "#/admin/invites/file");
    await page.locator('input[type="file"]').setInputFiles(csv);
    await page.getByRole("button", { name: "Invite 300 people" }).waitFor();
    const t = await text(page);
    expect(t.includes("“feil.adresse(at)example.org” is not an email address. Correct row 302 in the file and choose it again."), t);
    expect(t.includes("1 already has an account"), t);
    expect((await page.locator('input[type="file"]').evaluate((x) => x.files[0]?.name)) === "people-made-up.csv", "the field forgot the name");
    await shots(page, "file-preview");
  });
  await step("a file: leaving asks first, Stay keeps it, a reload keeps the rows and ticks", async () => {
    await page.getByRole("button", { name: /^Show 300 can be invited/ }).click();
    await page.getByRole("checkbox", { name: /guest\.number0@/ }).uncheck();
    await page.getByRole("button", { name: "Invite 299 people" }).waitFor();
    for (const leave of [
      () => page.getByRole("navigation", { name: "Administration" }).getByRole("link", { name: "Invitations" }).click(),
      () => page.getByTestId("crumbs").getByRole("link", { name: "Invitations" }).click(),
      () => page.goBack(),
    ]) {
      await leave();
      await dialog(page).getByText("Leave this import?").waitFor();
      expect(await page.evaluate(() => location.hash === "#/admin/invites/file"), "the address left");
      await dialog(page).getByRole("button", { name: "Stay" }).press("Enter");
      await dialog(page).waitFor({ state: "detached" });
      await page.getByRole("button", { name: "Invite 299 people" }).waitFor();
    }
    await page.reload();
    await settled(page);
    await page.getByRole("button", { name: "Invite 299 people" }).waitFor();
    const elsewhere = await page.evaluate(() => Object.keys(localStorage).filter((k) => k.includes("invite")));
    expect(elsewhere.length === 0, "kept beyond the tab: " + elsewhere);
  });
  await step("a file: invited, the new addresses are copied and nothing is kept", async () => {
    await page.getByRole("button", { name: "Invite 299 people" }).click();
    await page.getByRole("heading", { name: "299 invited" }).waitFor({ timeout: 60_000 });
    await page.getByRole("button", { name: "Copy the 299 new addresses" }).click();
    expect((await page.evaluate(() => navigator.clipboard.readText())).split("\n").length === 299, "copy");
    expect(await page.evaluate(() => Object.keys(sessionStorage).every((k) => !k.includes("invite"))), "rows are still stored");
    await shots(page, "file-done");
    await page.getByTestId("crumbs").getByRole("link", { name: "Invitations" }).click();
    await page.getByRole("table", { name: "Invitations" }).waitFor();
    expect((await dialog(page).count()) === 0, "asks although done");
  });
  await step("a file: Leave goes where one wanted and forgets it", async () => {
    await go(page, "admin/invites/file");
    await page.locator('input[type="file"]').setInputFiles(csv);
    await page.getByTestId("csv-summary").waitFor();
    await page.getByRole("navigation", { name: "Administration" }).getByRole("link", { name: "Mail" }).click();
    await dialog(page).getByRole("button", { name: "Leave" }).click();
    await page.getByRole("heading", { name: "Mail", level: 1 }).waitFor();
    expect(await page.evaluate(() => Object.keys(sessionStorage).every((k) => !k.includes("invite"))), "rows are still stored");
  });

  await step("diagnostics: plain first sentence, search, links and what to do", async () => {
    const view = {
      server_on: true,
      groups: [{ step: "push", code: "quota", computers: 1, count: 2, versions: ["0.13.0"], version_count: 1, first: Date.now() - 1000, last: Date.now() }],
      events: [{ device_id: "01SEEDDEV00000000000000001", computer: "DESKTOP-001", account: "Person Example 1", at: Date.now(), version: "0.13.0", os: "linux", os_version: "7", arch: "amd64", browser: "firefox", step: "push", code: "quota", kind: "", count: 2, duration_ms: 0, files: 0, bytes: 0, memory_mb: 0 }],
      computers: [{ id: "01SEEDDEV00000000000000001", name: "DESKTOP-001", account: "Person Example 1" }],
      versions: ["0.13.0"],
      accounts: [],
      steps: [],
    };
    const d = await open(1280, "admin/diagnostics", {
      "**/app/api/admin/diag*": (r) => r.fulfill({ json: view }),
    });
    const t = await text(d);
    expect(t.includes("Problems that computers reported in the last 14 days, from people who agreed to send them."), t);
    expect(t.includes("Raise the person's storage limit"), "nothing to do");
    expect((await d.getByTestId("diag-events").getByRole("link", { name: "DESKTOP-001" }).getAttribute("href")) === "#/admin/devices/01SEEDDEV00000000000000001", "link");
    await d.getByRole("searchbox", { name: "Search computer or person" }).fill("desk");
    await d.waitForFunction(() => location.hash.includes("q=desk"));
    await d.waitForLoadState("networkidle");
    expect(d.sent.some((r) => r.url.includes("diag?q=desk")), "the server was not asked");
    await shots(d, "diagnostics");
    await d.context().close();
  });

  await step("360 px: buttons are large enough, signing out is a red hold button", async () => {
    await page.setViewportSize({ width: 360, height: 800 });
    const small = [];
    for (const hash of ["admin/devices/01SEEDDEV00000000000000001", "admin/invites", "admin/mail", "admin/enrollments"]) {
      await go(page, hash);
      small.push(...(await page.evaluate(() => [...document.querySelectorAll(".admin .btn, .topbar .btn")].filter((b) => b.offsetParent && b.getBoundingClientRect().height < 43.5).map((b) => location.hash + " " + b.textContent.trim()))));
    }
    expect(!small.length, "too small: " + [...new Set(small)].slice(0, 8).join(", "));
    const [out, held] = await page.evaluate(() => {
      const red = getComputedStyle(document.documentElement).getPropertyValue("--bad").trim();
      const probe = Object.assign(document.createElement("i"), { className: "probe" });
      document.body.append(probe);
      probe.style.color = red;
      const bad = getComputedStyle(probe).color;
      probe.remove();
      return [getComputedStyle(document.querySelector(".topbar .btn.hold")).color === bad, document.querySelector(".topbar .btn.hold span").textContent];
    });
    expect(out && held === "Hold to sign out", "sign out: " + held + (out ? "" : " (not red)"));
  });
  await page.context().close();
}
await step("no script errors", async () => errors.slice(0, 3).join(" | "));
await browser.close();
console.log(`== ${pass} passed, ${fail} failed`);
process.exit(fail ? 1 : 0);
