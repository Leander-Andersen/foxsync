// Browser test of Admin > Costs (design section 121). Driven by agent/scripts/e2e-costs.sh.
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { chromium } from "playwright";
import { pic } from "./icons.mjs";

const E = process.env;
const need = (k) => E[k] ?? (console.error("missing env " + k), process.exit(2));
const REMOTE = need("GUI_REMOTE_URL"), SHOTS = need("GUI_SHOTS");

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
const browser = await chromium.launch({ executablePath: findChromium() });
const errors = [];
const p = await (await browser.newContext({ viewport: { width: 1280, height: 900 } })).newPage();
p.on("pageerror", (e) => errors.push(String(e)));
p.on("console", (m) => /Content Security Policy/.test(m.text()) && errors.push(m.text()));
const go = (hash) => p.evaluate((h) => (location.hash = h), hash);
/** light, dark and a phone's width; a page wider than the phone fails */
async function pictures(name) {
  for (const [suffix, scheme, width] of [["light", "light", 1280], ["dark", "dark", 1280], ["phone", "light", 390]]) {
    await p.emulateMedia({ colorScheme: scheme });
    await p.setViewportSize({ width, height: 900 });
    await pic(p, { path: path.join(SHOTS, `${name}-${suffix}.png`), fullPage: true });
    const over = await p.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
    if (over > 0) throw new Error(`${name}: wider than the window by ${over}`);
  }
  await p.emulateMedia({ colorScheme: "light" });
  await p.setViewportSize({ width: 1280, height: 900 });
}

await p.goto(REMOTE + "#/admin/costs");
await step("the menu has Costs, and the page has totals, accounts and the estimate", async () => {
  await p.getByRole("link", { name: "Costs" }).first().waitFor();
  await p.getByTestId("cost-total").waitFor();
  if ((await p.getByTestId("cost-accounts").locator("li").count()) < 2) throw new Error("accounts missing");
  const text = await p.locator(".costs").innerText();
  for (const want of ["Total (estimated)", "Counting since", "the bill is lower", "one tenant today", "If each is like the average"])
    if (!text.includes(want)) throw new Error("no " + want);
});
await step("pictures of the page", () => pictures("costs"));
await step("an estimate for 300 accounts", async () => {
  await p.getByLabel("Number of accounts").fill("300");
  await p.getByTestId("estimate-average").filter({ hasText: "a month" }).waitFor();
});
await step("a price is changed, a currency typed in, and taken back to the list price", async () => {
  await p.getByTestId("fold-cost-prices").getByRole("button").first().click();
  await p.getByLabel("Price of Worker requests").fill("30");
  await p.getByLabel("Second currency (3 letters)").fill("nok");
  await p.getByLabel("Its units for one US dollar").fill("11");
  await p.getByRole("button", { name: "Save" }).click();
  await p.getByTestId("cost-total").filter({ hasText: "NOK" }).waitFor();
  await pictures("costs-prices");
  await p.getByRole("button", { name: "Back to list price" }).click();
  await p.getByRole("button", { name: "Back to list price" }).waitFor({ state: "detached" });
});
await step("an account line by line, with its profiles", async () => {
  await p.getByTestId("cost-accounts").locator("a").first().click();
  await p.getByTestId("cost-lines").waitFor();
  await p.getByTestId("cost-profiles").locator("li").first().waitFor();
  const text = await p.locator(".costs").innerText();
  for (const want of ["measured", "estimated", "Worker requests", "D1 rows written"]) if (!text.includes(want)) throw new Error("no " + want);
  await pictures("costs-account");
});
await step("the shared part, with the plan's fee on a line of its own", async () => {
  await go("#/admin/costs/shared");
  await p.locator('[data-line="plan"]').waitFor();
  await p.getByRole("button", { name: "This month so far" }).click();
  await pictures("costs-shared");
});
if (errors.length) (fail++, console.log("  FAIL: page errors -- " + errors.slice(0, 3).join(" | ")));
await browser.close();
process.exit(fail ? 1 : 0);
