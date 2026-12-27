// Small leftovers of the pages and the walkthrough. Driven by agent/scripts/e2e-leftovers.sh.
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { spawn, spawnSync } from "node:child_process";
import { chromium } from "playwright";
import { launch } from "./launch.mjs";

const need = (k) => process.env[k] ?? (console.error("missing env " + k), process.exit(2));
const SERVER = need("LO_SERVER"), FS = need("LO_FS"), DIR = need("LO_DIR");
const ALICE = "alice@example.org", BOB = "bob@example.org";

let pass = 0, fail = 0, shot = 0;
const pages = [], procs = [];
async function step(name, fn) {
  try {
    await fn();
    pass++;
    console.log("  PASS: " + name);
  } catch (e) {
    fail++;
    console.log("  FAIL: " + name + " -- " + String(e.message ?? e).split("\n").slice(0, 6).join(" | "));
    for (const p of pages) await p.screenshot({ path: path.join(DIR, `fail-${++shot}.png`), fullPage: true }).catch(() => {});
  }
}
const expect = (cond, msg) => {
  if (!cond) throw new Error(msg);
};
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
async function until(what, fn, ms = 30_000) {
  for (const end = Date.now() + ms; Date.now() < end; await sleep(200)) if (await fn()) return;
  throw new Error("timed out waiting for " + what);
}

const web = async (email, p, init = {}) => {
  const r = await fetch(SERVER + p, { ...init, headers: { "X-Dev-Email": email, "Content-Type": "application/json", Origin: SERVER } });
  expect(r.ok, `${p}: HTTP ${r.status}`);
  return r.json();
};
const approve = (email, code) => web(email, "/app/api/enrollments/approve", { method: "POST", body: JSON.stringify({ user_code: code }) });

const home = (n) => path.join(DIR, n);
const env = (n) => ({ ...process.env, FOXSYNC_HOME: home(n) });
const cfg = (n) => JSON.parse(fs.readFileSync(path.join(home(n), ".config/foxsync/config.json"), "utf8"));
const writeCfg = (n, c) => fs.writeFileSync(path.join(home(n), ".config/foxsync/config.json"), JSON.stringify(c));
const run = (n, ...a) => spawnSync(FS, a, { env: env(n), encoding: "utf8", timeout: 60_000, input: "" });
const must = (n, ...a) => {
  const r = run(n, ...a);
  expect(r.status === 0, `${a.join(" ")}: ${r.stdout}${r.stderr}`);
  return r.stdout + r.stderr;
};
const revoke = (email, n) => web(email, `/app/api/devices/${cfg(n).device_id}`, { method: "DELETE" });

function seed(n) {
  const root = path.join(home(n), ".mozilla/firefox");
  fs.mkdirSync(path.join(root, "a.default"), { recursive: true });
  fs.writeFileSync(path.join(root, "profiles.ini"), "[Profile0]\nName=default\nIsRelative=1\nPath=a.default\nDefault=1\n");
  fs.writeFileSync(path.join(root, "a.default/prefs.js"), `user_pref("deadends.marker", "${n}");\n`);
}
const browserData = (n) => fs.readFileSync(path.join(home(n), ".mozilla/firefox/a.default/prefs.js"), "utf8");

/** A CLI command that keeps running: its output so far, and its exit. tty: on a pseudo terminal. */
function start(n, args, tty = false) {
  const relay = "import os,pty,sys,select\npid,fd=pty.fork()\nif pid==0: os.execv(sys.argv[1],sys.argv[1:])\nwhile True:\n r=select.select([fd,0],[],[])[0]\n if 0 in r: os.write(fd,os.read(0,100))\n if fd in r:\n  try: d=os.read(fd,4096)\n  except OSError: break\n  if not d: break\n  os.write(1,d)\nsys.exit(os.waitstatus_to_exitcode(os.waitpid(pid,0)[1]))";
  const p = tty ? spawn("python3", ["-I", "-c", relay, FS, ...args], { env: env(n) }) : spawn(FS, args, { env: env(n), stdio: ["pipe", "pipe", "pipe"] });
  procs.push(p);
  const c = { out: "", p, code: null };
  p.stdout.on("data", (d) => (c.out += d));
  p.stderr.on("data", (d) => (c.out += d));
  c.done = new Promise((r) => p.on("exit", (x) => r((c.code = x))));
  c.says = async (re) => {
    await until(`${re} from foxsync ${args.join(" ")}: ${c.out}`, () => re.test(c.out) || c.code !== null, 20_000);
    expect(re.test(c.out), "it ended without saying it: " + c.out);
    return re.exec(c.out);
  };
  c.approveAs = async (email, nth = 0) => {
    const re = /enter the code:\s+([A-Z0-9]{4}-[A-Z0-9]{4})/g;
    await until("an approval code: " + c.out, () => [...c.out.matchAll(re)].length > nth || c.code !== null, 20_000);
    const m = [...c.out.matchAll(re)][nth];
    expect(m, "no code: " + c.out);
    await approve(email, m[1]);
  };
  return c;
}

/** A computer set up from the CLI in an account, with one linked and pushed profile. Returns the recovery key. */
async function setUp(n, email, profile, recovery) {
  seed(n);
  const c = start(n, ["enroll", "--server", SERVER, "--name", n, "--poll-interval", "1s", ...(recovery ? ["--recovery-key", recovery] : [])]);
  await c.approveAs(email);
  expect((await c.done) === 0, c.out);
  if (profile) {
    must(n, "link", "default", "--new", profile);
    must(n, "push");
  }
  return /fsrk1[a-z0-9-]+/.exec(c.out)?.[0];
}

const chromiumPath = () => {
  if (process.env.PLAYWRIGHT_CHROMIUM) return process.env.PLAYWRIGHT_CHROMIUM;
  const base = path.join(os.homedir(), ".cache", "ms-playwright");
  const d = fs.readdirSync(base).filter((x) => /^chromium_headless_shell-\d+$/.test(x)).sort((a, b) => b.split("-")[1] - a.split("-")[1])[0];
  return path.join(base, d, "chrome-headless-shell-linux64", "chrome-headless-shell");
};
const browser = await chromium.launch({ executablePath: chromiumPath(), args: ["--no-sandbox"] });
const sessions = {};
function gui(n, ...args) {
  const out = must(n, "gui", "--no-open", ...args);
  const s = JSON.parse(fs.readFileSync(path.join(home(n), ".local/share/foxsync/ui-session.json"), "utf8"));
  sessions[n] = s.url;
  return out;
}
async function open(n, route = "") {
  const ctx = await browser.newContext({ viewport: { width: 1100, height: 900 } });
  const page = await ctx.newPage();
  page.setDefaultTimeout(20_000);
  page.errors = [];
  page.on("pageerror", (e) => page.errors.push(String(e)));
  pages.push(page);
  await page.goto(await launch(sessions[n], route));
  return page;
}
const code = async (page) => (await page.getByTestId("approve-code").innerText()).trim();
const heading = (page, name) => page.getByRole("heading", { name }).waitFor();
const hold = async (page, name) => {
  await page.getByRole("button", { name }).hover();
  await page.mouse.down();
  await page.waitForTimeout(3300);
  await page.mouse.up();
};

console.log("##### the first computer: the CLI's words about the recovery key, then a second one");
let key = "";
await step("the recovery key is followed by two whole sentences", async () => {
  seed("work");
  const c = start("work", ["enroll", "--server", SERVER, "--name", "work", "--poll-interval", "1s"]);
  await c.approveAs(ALICE);
  expect((await c.done) === 0, c.out);
  key = /fsrk1[a-z0-9-]+/.exec(c.out)[0];
  expect(c.out.includes("it is the only way back when every computer of the account is lost.\nA computer that has the key can show it again"), c.out);
  expect(!c.out.includes("\nunlock your data"), "half a sentence: " + c.out);
  must("work", "link", "default", "--new", "Work");
  must("work", "push");
});

console.log("##### Connect again from the key step can be left");
seed("new");
gui("new", "--server", SERVER);
const p = await open("new");
const deny = (c) => web(ALICE, "/app/api/enrollments/deny", { method: "POST", body: JSON.stringify({ user_code: c }) });
await step("the waiting step says how long the code is valid, as the server does", async () => {
  await p.getByText("The code is valid for 10 minutes.").waitFor();
  expect((await p.getByTestId("go-back").count()) === 0, "Go back for a computer that has no approval");
  await approve(ALICE, await code(p));
  await p.getByTestId("choice-share").waitFor();
});
await step("Connect again, denied: Go back returns to the key step", async () => {
  await p.getByTestId("wrong-account").click();
  await deny(await code(p));
  await heading(p, "The request was denied");
  await p.reload();
  await heading(p, "The request was denied");
  await p.getByTestId("go-back").click();
  await p.getByTestId("choice-recovery").waitFor();
});
await step("while the new code waits, Go back drops it", async () => {
  await p.getByTestId("wrong-account").click();
  await p.getByTestId("approve-code").waitFor();
  await p.getByTestId("go-back").click();
  await p.getByTestId("choice-share").waitFor();
});
await step("removed meanwhile: going back says so, and no Go back is offered for the dead approval", async () => {
  await p.getByTestId("wrong-account").click();
  const c = await code(p);
  await revoke(ALICE, "new");
  await deny(c);
  await p.getByTestId("go-back").click();
  await heading(p, "This computer was removed from your account");
  await p.getByTestId("connect-again").click();
  const d = await code(p);
  expect((await p.getByTestId("go-back").count()) === 0, "Go back to a removed approval");
  await approve(ALICE, d);
});
await step("the walkthrough's recovery key field still unlocks", async () => {
  await p.getByTestId("recovery-input").fill("fsrk1wrong");
  await p.getByRole("button", { name: "Unlock" }).click();
  await p.getByText("That recovery key did not work").waitFor();
  await p.getByTestId("recovery-input").fill(key);
  await p.getByTestId("recovery-input").press("Enter");
  await heading(p, "Choose what to sync");
});

console.log("##### Settings: paused, and the website");
gui("work");
await step("a paused computer is resumed with a button on its Settings page", async () => {
  must("work", "pause");
  const s = await open("work", "/settings");
  await s.getByTestId("paused-settings").getByRole("button", { name: "Resume" }).click();
  await s.getByTestId("paused-settings").waitFor({ state: "detached" });
  await s.getByRole("link", { name: "Overview", exact: true }).first().click();
  await s.getByRole("link", { name: "Settings", exact: true }).first().click();
  await s.getByTestId("group-this").waitFor();
  expect((await s.getByTestId("paused-settings").count()) === 0, "still shown as paused");
});
const site = await (await browser.newContext({ extraHTTPHeaders: { "X-Dev-Email": ALICE } })).newPage();
site.setDefaultTimeout(20_000);
pages.push(site);
await step("the website says where a computer's settings are, without foxsync ui", async () => {
  await site.goto(SERVER + "/app/#/settings");
  await site.getByText("syncing that was paused there is resumed there: open foxsync from the application menu").waitFor();
  expect(!(await site.locator("body").innerText()).includes("foxsync ui"), "names foxsync ui");
});
await step("a name from the address is cut between characters, not through an emoji", async () => {
  const ov = await web(ALICE, "/app/api/overview");
  const id = ov.profiles.find((x) => x.name === "Work").id;
  await site.goto(`${SERVER}/app/#/profile/${id}?delete=1&from=${encodeURIComponent("a".repeat(79) + "\u{1F98A}zzz")}`);
  const t = site.getByText("a".repeat(79));
  await t.first().waitFor();
  const text = await site.locator("body").innerText();
  expect(text.includes("a\u{1F98A}") && !text.includes("\u{1F98A}z"), "cut: " + text.slice(text.indexOf("aaaa"), text.indexOf("aaaa") + 90));
});
console.log("##### dead ends: an update that is needed, a page whose program ended");
const settingsPage = await open("work", "/settings");
await step("the server wants a newer version: Settings has the Install the overview points to", async () => {
  await settingsPage.getByTestId("device-updates").waitFor();
  expect((await settingsPage.getByTestId("install-update").count()) === 0, "Install with nothing to install");
  const st = await (await fetch(`${sessions.work.split("/#")[0]}/local-api/status`, { headers: { authorization: "Bearer " + sessions.work.split("#t=")[1] } })).json();
  const note = { quota: "agent_too_old", agent_version: st.version, message: "This computer must update before it can sync changes.", at: Date.now(), retry_at: Date.now() + 600_000 };
  fs.writeFileSync(path.join(home("work"), ".local/share/foxsync/quota-note.json"), JSON.stringify(note), { mode: 0o600 });
  await settingsPage.reload();
  await settingsPage.getByTestId("update-pending").getByText("Update needed").waitFor();
  await settingsPage.getByTestId("install-update").waitFor();
  fs.rmSync(path.join(home("work"), ".local/share/foxsync/quota-note.json"));
});
await step("a page left open after foxsync ended says how to open it again", async () => {
  const s = await open("work");
  await s.getByRole("link", { name: "Settings", exact: true }).first().waitFor();
  // the overview must have loaded: the menu is there before it, and a page whose program ends first has no Refresh
  await s.getByTestId("refresh").first().waitFor();
  const pid = JSON.parse(fs.readFileSync(path.join(home("work"), ".local/share/foxsync/ui-session.json"), "utf8")).pid;
  process.kill(pid, "SIGTERM"); // the server this run started
  await sleep(1000);
  await s.getByRole("button", { name: /Refresh/ }).first().click();
  await s.getByText("Open it again from the application menu").first().waitFor();
});

for (const p of pages.filter((p) => p.errors)) if (p.errors.length) await step("page errors", async () => expect(false, p.errors.join(" | ")));
for (const p of procs) if (p.exitCode === null) p.kill("SIGTERM");
await browser.close();
console.log(`== ${pass} passed, ${fail} failed`);
process.exit(fail ? 1 : 0);
