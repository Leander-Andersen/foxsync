// The pages of the installed Windows program, looked at from this side through the tunnel (realuse.py).
//   node realpages.mjs <one-time url> <folder for pictures> <step: switch|repair|all>
// Prints one JSON line: { ok, problems: [...], seen: {...} }.
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { createRequire } from "node:module";

const [url, shots, step] = process.argv.slice(2);
const { chromium } = createRequire(new URL("../../../ui/package.json", import.meta.url))("playwright");
const cache = path.join(os.homedir(), ".cache", "ms-playwright");
const dir = fs.readdirSync(cache).filter((d) => /^chromium_headless_shell-\d+$/.test(d)).sort().pop();
const browser = await chromium.launch({ executablePath: path.join(cache, dir, "chrome-headless-shell-linux64", "chrome-headless-shell"), args: ["--no-sandbox"] });
const page = await browser.newPage({ viewport: { width: 1100, height: 900 } });
const problems = [], seen = {};
page.on("pageerror", (e) => problems.push("script error: " + e.message.slice(0, 200)));
page.on("response", (r) => r.status() >= 400 && problems.push(r.status() + " " + new URL(r.url()).pathname));
await page.goto(url);
await page.locator("nav").first().waitFor({ timeout: 30_000 });
const go = async (name) => {
  await page.getByRole("link", { name, exact: true }).first().click();
  await page.waitForTimeout(3000);
};
const shot = (n) => page.screenshot({ path: path.join(shots, n + ".png"), fullPage: true });
if (step === "switch" || step === "repair") {
  await go("Settings");
  // a click, not check(): the box shows what foxsync answered, a moment later
  if (step === "switch") await page.locator('[data-testid="sign-in-switch"]').click();
  else await page.getByRole("button", { name: "Repair", exact: true }).first().click();
  await page.waitForTimeout(8000);
  await shot("win-" + step);
} else {
  for (const name of ["Profiles", "Conflicts", "This computer", "Computers", "Account", "Settings", "Privacy"]) {
    try {
      await go(name);
      await shot("win-" + name.toLowerCase().replaceAll(" ", "-"));
      seen[name] = (await page.locator("main, .main").first().innerText()).slice(0, 4000);
    } catch (e) {
      problems.push(name + ": " + String(e.message).split("\n")[0]);
    }
  }
}
await browser.close();
console.log(JSON.stringify({ ok: problems.length === 0, problems, seen }));
