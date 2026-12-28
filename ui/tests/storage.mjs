// The storage pages of an administrator: an account, one of its profiles, a backup group; "Clean up now" by holding the
// button. At 360, 1280 and 1660 px, light and dark. Driven by agent/scripts/e2e-storage.sh.
import { execSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { chromium } from "playwright";
import { pic } from "./icons.mjs";

const E = process.env;
const need = (k) => E[k] ?? (console.error("missing env " + k), process.exit(2));
const SERVER = need("ST_SERVER"), SHOTS = need("ST_SHOTS"), GID = need("ST_GROUP"), CLI = need("ST_CLI");
let pass = 0, fail = 0;
async function step(name, fn) {
  try {
    await fn();
    pass++;
    console.log("  PASS: " + name);
  } catch (e) {
    fail++;
    console.log("  FAIL: " + name + " -- " + String(e.message ?? e).split("\n").slice(0, 4).join(" | "));
  }
}
const must = (cond, say) => {
  if (!cond) throw new Error(say);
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

async function session(width, colorScheme) {
  const page = await (await browser.newContext({ viewport: { width, height: 900 }, colorScheme })).newPage();
  page.setDefaultTimeout(30_000);
  page.on("pageerror", (e) => errors.push(e.message));
  const open = async (hash, id) => {
    await page.goto(SERVER + "/app/#/admin/" + hash);
    await page.reload();
    await page.getByTestId(id).waitFor();
    await page.waitForLoadState("networkidle");
  };
  const shot = async (name) => {
    await pic(page, { path: path.join(SHOTS, `${name}-${width}${colorScheme === "dark" ? "-dark" : ""}.png`), fullPage: true });
    const wide = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
    must(wide <= 1, `${name}: scrolls sideways by ${wide} px`);
  };
  return { page, open, shot };
}

const desk = await session(1280, "light");
let account = "", profile = "";
await step("the account's page shows the bar, its parts and its profiles", async () => {
  await desk.page.goto(SERVER + "/app/#/admin/accounts");
  await desk.page.locator(".admin-page a", { hasText: "Alice" }).first().click();
  await desk.page.getByTestId("storage-account").waitFor();
  account = desk.page.url().split("/accounts/")[1];
  const legend = await desk.page.getByTestId("storage-account").getByTestId("slegend").innerText();
  for (const word of ["In use now", "Older versions", "Clean-up would free", "Free"]) must(legend.includes(word), "no " + word + " in " + legend);
  must((await desk.page.getByTestId("storage-profile").count()) === 1, "one profile");
  must(/deletes 2 old versions/.test(await desk.page.getByTestId("cleanup").innerText()), await desk.page.getByTestId("cleanup").innerText());
  // every part that is there can be seen, also the small ones
  for (const seg of await desk.page.getByTestId("storage-account").getByTestId("sbar").first().locator(".seg").all()) must((await seg.boundingBox()).width >= 4, "a part is narrower than 4 px");
});

const pictures = async () => {
  for (const [width, scheme] of [[1280, "light"], [1660, "light"], [360, "light"], [1280, "dark"], [360, "dark"]]) {
    const s = await session(width, scheme);
    await s.open(`accounts/${account}`, "storage-account");
    await s.shot("account");
    await s.open(`accounts/${account}/${profile}`, "storage-one");
    await s.shot("profile");
    await s.open(`backup/groups?g=${GID}`, "storage-group");
    await s.shot("group");
    await s.page.context().close();
  }
};

await step("a profile opens its own page, and back leads to the account", async () => {
  await desk.page.getByTestId("storage-profile").locator("a").click();
  await desk.page.getByTestId("storage-one").waitFor();
  profile = desk.page.url().split("/").pop();
  must((await desk.page.getByTestId("storage-part").count()) >= 1, "no part");
  await desk.page.getByTestId("crumbs").locator("a", { hasText: "Alice" }).click();
  await desk.page.getByTestId("storage-account").waitFor();
});
await step("pictures: account, profile and group, light and dark", pictures);

await step("the group's page shows its accounts and opens one", async () => {
  await desk.open(`backup/groups?g=${GID}`, "storage-group");
  must((await desk.page.getByTestId("storage-member").count()) === 2, "two accounts");
  await desk.page.getByTestId("storage-member").locator("a", { hasText: "Alice" }).click();
  await desk.page.getByTestId("storage-account").waitFor();
});

await step("a short press cleans nothing; holding the button deletes the two old versions", async () => {
  await desk.open(`accounts/${account}/${profile}`, "storage-one");
  const button = desk.page.getByTestId("cleanup").locator("button");
  await button.click();
  await desk.page.waitForTimeout(500);
  must((await desk.page.getByTestId("cleanup").locator("button").count()) === 1, "gone after a click");
  await button.hover();
  await desk.page.mouse.down();
  await desk.page.waitForTimeout(3400);
  await desk.page.mouse.up();
  await desk.page.getByText("Nothing to clean up").waitFor();
  // these versions are minutes old: their room comes back a day later, and the page says so instead of "0 B freed"
  await desk.page.getByText(/goes within a day/).first().waitFor();
  const said = execSync(`${CLI} admin backup cleanup Alice`, { encoding: "utf8" });
  must(said.startsWith("0 old version(s) can go"), said);
  await desk.shot("cleaned");
  await desk.open(`accounts/${account}`, "storage-account");
  const legend = await desk.page.getByTestId("storage-account").getByTestId("slegend").innerText();
  must(legend.includes("Not used, goes within a day"), legend);
  await desk.shot("cleaned-account");
});
await step("no errors on the pages", async () => must(errors.length === 0, errors.join("; ")));

await browser.close();
console.log(`== ${pass} passed, ${fail} failed`);
process.exit(fail ? 1 : 0);
