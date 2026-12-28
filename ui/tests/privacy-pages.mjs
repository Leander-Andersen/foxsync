// Browser test of the privacy pages (design section 113). Driven by agent/scripts/e2e-privacy.sh.
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { chromium } from "playwright";
import { pic } from "./icons.mjs";
import { launch } from "./launch.mjs";

const E = process.env;
const need = (k) => E[k] ?? (console.error("missing env " + k), process.exit(2));
const LOCAL = need("GUI_LOCAL_URL"), REMOTE = need("GUI_REMOTE_URL"), SERVER = need("GUI_SERVER"), SHOTS = need("GUI_SHOTS");

let fail = 0;
async function step(name, fn) {
  try {
    if ((await fn()) === false) throw new Error("not true");
    console.log("  PASS: " + name);
  } catch (e) {
    fail++;
    console.log("  FAIL: " + name + " -- " + String(e.message ?? e).split("\n").slice(0, 4).join(" | "));
  }
}
function findChromium() {
  if (E.PLAYWRIGHT_CHROMIUM) return E.PLAYWRIGHT_CHROMIUM;
  const base = path.join(os.homedir(), ".cache", "ms-playwright");
  const d = fs.readdirSync(base).filter((x) => /^chromium_headless_shell-\d+$/.test(x)).sort((a, b) => parseInt(b.split("-")[1]) - parseInt(a.split("-")[1]))[0];
  return path.join(base, d, "chrome-headless-shell-linux64", "chrome-headless-shell");
}
const PHASE = E.GUI_PHASE ?? "";
const browser = await chromium.launch({ executablePath: findChromium() });
const errors = [];
async function open(url, opts = {}) {
  const p = await (await browser.newContext({ viewport: { width: 1280, height: 800 }, acceptDownloads: true, ...opts })).newPage();
  p.on("pageerror", (e) => errors.push(String(e)));
  p.on("console", (m) => /Content Security Policy/.test(m.text()) && errors.push(m.text()));
  await p.goto(url);
  return p;
}
const go = (p, hash) => p.evaluate((h) => (location.hash = h), hash);
/** light, dark and a phone's width */
async function pictures(p, name) {
  for (const [suffix, scheme, width] of [["light", "light", 1280], ["dark", "dark", 1280], ["phone", "light", 390]]) {
    await p.emulateMedia({ colorScheme: scheme });
    await p.setViewportSize({ width, height: 800 });
    await pic(p, { path: path.join(SHOTS, `${name}-${suffix}.png`), fullPage: true });
  }
  await p.emulateMedia({ colorScheme: "light" });
  await p.setViewportSize({ width: 1280, height: 800 });
}
const fits = async (p) => {
  await p.setViewportSize({ width: 390, height: 800 });
  const over = await p.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
  await p.setViewportSize({ width: 1280, height: 800 });
  if (over > 0) throw new Error("wider than a phone by " + over);
};

if (PHASE === "delete") {
  const p = await open(REMOTE + "#/settings", { extraHTTPHeaders: { "X-Dev-Email": "dev2@example.org" } });
  await step("Settings: the person deletes their own account by typing their address and holding", async () => {
    const box = p.getByTestId("own-delete");
    await box.waitFor();
    await box.getByRole("button", { name: "Send me a code" }).click();
    const field = box.getByLabel("Code from the mail");
    await field.waitFor().catch(async (e) => {
      throw new Error((await box.innerText()).replaceAll("\n", " / ") + " // " + e.message);
    });
    const hold = box.getByRole("button", { name: "Hold to delete your account" });
    const mails = await (await fetch(need("GUI_FAKE_MAIL") + "/seen")).json();
    const code = /confirm it is: (\d{8})/.exec(mails.at(-1).body.text_body)[1];
    await box.getByLabel("Type your email address to confirm").fill("dev2@example.org");
    if (!(await hold.isDisabled())) throw new Error("not locked without the code");
    // a wrong code: refused, nothing deleted
    await field.fill(code === "00000000" ? "11111111" : "00000000");
    await hold.hover();
    await p.mouse.down();
    await p.waitForTimeout(3600);
    await p.mouse.up();
    await box.getByText("That is not the code").waitFor();
    await field.fill(code);
    await box.scrollIntoViewIfNeeded();
    await pictures(p, "delete");
    await hold.hover();
    await p.mouse.down();
    await p.waitForTimeout(3600);
    await p.mouse.up();
    await p.getByText(/Your account is being deleted|Ask for an account|Request access/).first().waitFor();
  });
  await browser.close();
  process.exit(fail ? 1 : 0);
}

// a session address is traded for a one-time code first (launch.mjs)
const local = await open(await launch(LOCAL));
await local.getByRole("navigation", { name: "Main" }).waitFor();

await step("the public page: nobody named, the table, fits a phone, prints", async () => {
  const p = await open(SERVER + "/privacy");
  await p.getByText("Not filled in yet").waitFor();
  if ((await p.locator("article").count()) < 15) throw new Error("rows missing");
  await fits(p);
  await p.emulateMedia({ media: "print" });
  await p.pdf({ path: path.join(SHOTS, "privacy.pdf") }).catch(() => {});
  await p.emulateMedia({ media: "screen" });
  await pictures(p, "public");
});

const web = await open(REMOTE);
await step("website: the banner, a link to the notice, and the menu link", async () => {
  await web.getByTestId("privacy-notice").waitFor();
  const href = await web.getByRole("link", { name: "Read the privacy notice" }).getAttribute("href");
  if (!href.endsWith("/privacy")) throw new Error(href);
  await web.locator(".foot").getByRole("link", { name: "Privacy" }).waitFor();
  await pictures(web, "banner");
});
await step("Admin shows that nobody is named, and saving fills the public page", async () => {
  await go(web, "#/admin/accounts");
  await web.getByTestId("privacy-todo").getByRole("link", { name: "Fill it in" }).click();
  await web.getByText("Nobody is named yet").waitFor();
  await pictures(web, "admin");
  await web.getByLabel("Name of the person or organisation").fill("Example Club");
  await web.getByLabel("How to reach them").fill("privacy@example.org");
  await web.getByLabel("Country").fill("Norway");
  await web.getByRole("button", { name: "Save" }).click();
  await web.getByText("Saved.").waitFor();
  const html = await (await fetch(SERVER + "/privacy")).text();
  if (!html.includes("Example Club") || html.includes("Not filled in")) throw new Error("public page not changed");
  await go(web, "#/admin/accounts");
  await web.getByRole("heading", { level: 1 }).waitFor();
  if (await web.getByTestId("privacy-todo").count()) throw new Error("still a to do");
});
await step("Settings: my data comes down as a file", async () => {
  await go(web, "#/settings");
  const card = web.getByTestId("privacy-card");
  const [dl] = await Promise.all([web.waitForEvent("download"), card.getByRole("button", { name: "Download my data" }).click()]);
  const data = JSON.parse(fs.readFileSync(await dl.path(), "utf8"));
  if (data.computers.length !== 2) throw new Error("computers " + data.computers.length);
  await card.scrollIntoViewIfNeeded();
  await pictures(web, "settings");
});
await step("deleting one's own account is off until Admin says so", async () => {
  await web.getByTestId("own-delete-off").waitFor();
  await go(web, "#/admin/privacy");
  const box = web.getByTestId("self-delete-setting").getByRole("checkbox");
  if (await box.isChecked()) throw new Error("on by itself");
  await web.getByTestId("self-delete-needs-mail").waitFor();
  if (!(await box.isDisabled())) throw new Error("can be switched on without mail");
  await pictures(web, "admin-self-delete-no-mail");
  const saved = await web.evaluate(() =>
    fetch("api/admin/mail", {
      method: "PUT",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ method: "api", api_key: "api-" + "A1".repeat(16), from_name: "foxsync", from_address: "foxsync@example.org", per_minute: 20, per_hour: 200, per_day: 500 }),
    }).then((r) => r.status),
  );
  if (saved !== 200) throw new Error("mail not set up: " + saved);
  await web.reload();
  await box.waitFor();
  await box.check();
  await web.waitForFunction(() => !document.querySelector('[data-testid="self-delete-setting"] input').disabled);
  await pictures(web, "admin-self-delete");
  await go(web, "#/settings");
  // the configured administrator is told why not
  await web.getByTestId("own-delete-refused").waitFor();
});
await step("local app: the same banner, and I have read it ends it on both", async () => {
  await local.getByTestId("privacy-notice").getByRole("button", { name: "I have read it" }).waitFor();
  await pictures(local, "local-banner");
  await local.getByRole("button", { name: "I have read it" }).click();
  await local.getByTestId("privacy-notice").waitFor({ state: "detached" });
  await web.reload();
  await web.getByTestId("privacy-card").waitFor();
  await web.waitForTimeout(1000);
  if (await web.getByTestId("privacy-notice").count()) throw new Error("website still asks");
});
await step("local app: download and the link to the server's notice", async () => {
  await go(local, "#/settings");
  const card = local.getByTestId("privacy-card");
  await card.getByRole("link", { name: /What this server stores/ }).waitFor();
  const [dl] = await Promise.all([local.waitForEvent("download"), card.getByRole("button", { name: "Download my data" }).click()]);
  if (!JSON.parse(fs.readFileSync(await dl.path(), "utf8")).sign_ins) throw new Error("not the file");
});
await step("no page errors", () => errors.length === 0 || Promise.reject(new Error(errors.join("; "))));

await browser.close();
process.exit(fail ? 1 : 0);
