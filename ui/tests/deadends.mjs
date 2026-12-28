// Dead ends while connecting (DESIGN section 91). Driven by agent/scripts/e2e-deadends.sh.
import fs from "node:fs";
import http from "node:http";
import os from "node:os";
import path from "node:path";
import { spawn, spawnSync } from "node:child_process";
import { chromium } from "playwright";
import { launch } from "./launch.mjs";

const need = (k) => process.env[k] ?? (console.error("missing env " + k), process.exit(2));
const SERVER = need("DE_SERVER"), FS = need("DE_FS"), DIR = need("DE_DIR");
const NEW_ADDRESS = SERVER.replace("127.0.0.1", "localhost"); // the same server under another name
const DEAD = "http://127.0.0.1:1";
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
  let later = false;
  p.stdout.on("data", (d) => {
    c.out += d;
    // at a terminal the privacy notice comes first: Enter leaves it for later (design section 113)
    if (tty && !later && /once you have read it/.test(c.out)) later = !!p.stdin.write("\n");
  });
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

console.log("##### H1: a wrong server address can be corrected");
fs.mkdirSync(home("typo"), { recursive: true });
gui("typo");
const p1 = await open("typo");
await step("a mistyped address is said in plain words and is not saved", async () => {
  await p1.getByLabel("Server address").fill(DEAD);
  await p1.getByRole("button", { name: "Continue" }).click();
  await p1.getByText(`Could not reach ${DEAD}. Check the address and your internet connection.`).waitFor();
  expect(!cfg0("typo").server, "saved: " + cfg0("typo").server);
  expect(!(await p1.locator("body").innerText()).includes("dial tcp"), "a raw error is shown");
});
await step("the right address can be typed in its place, and is saved once it answered", async () => {
  await p1.getByLabel("Server address").fill(SERVER);
  await p1.getByRole("button", { name: "Continue" }).click();
  await p1.getByTestId("approve-code").waitFor();
  expect(cfg("typo").server === SERVER, cfg("typo").server);
});
await step("the address can still be changed while the computer is not enrolled", async () => {
  await p1.getByTestId("change-address").click();
  await p1.getByLabel("Server address").fill(DEAD);
  await p1.getByRole("button", { name: "Continue" }).click();
  await p1.getByText(`Could not reach ${DEAD}.`).waitFor();
  expect(cfg("typo").server === SERVER, "the address that answered was replaced by one that did not");
  await p1.getByTestId("change-address").click();
  await p1.getByLabel("Server address").fill(SERVER);
  await p1.getByRole("button", { name: "Continue" }).click();
  await p1.getByTestId("approve-code").waitFor();
});
function cfg0(n) {
  try {
    return cfg(n);
  } catch {
    return {};
  }
}
await step("an address given by the installer replaces a wrong one in the open walkthrough", async () => {
  fs.mkdirSync(home("installer"), { recursive: true });
  gui("installer", "--server", DEAD);
  const p = await open("installer");
  await p.getByText(`Could not reach ${DEAD}.`).waitFor();
  await p.getByTestId("change-address").waitFor();
  gui("installer", "--server", SERVER);
  await p.getByTestId("approve-code").waitFor();
});

console.log("##### H2: approved from another account");
let bobKey = "", aliceKey = "";
await step("seed: Bob has an account key, a computer of Alice syncs a profile", async () => {
  bobKey = await setUp("bobs", BOB, "Shop");
  expect(bobKey, "no recovery key for Bob");
  aliceKey = await setUp("work", ALICE, "Work");
});
const before = cfg0("work");
const data = browserData("work");
gui("work");
const p2 = await open("work");
await step("connect again approved by Bob: it says so, not \"You're all set\", and nothing syncs", async () => {
  await revoke(ALICE, "work");
  await p2.reload();
  await p2.getByTestId("connect-again").click();
  await approve(BOB, await code(p2));
  await heading(p2, "Another account approved this computer");
  await p2.getByText('Approved by the account "Bob"').waitFor();
  await p2.getByText('belong to the account "Alice"').waitFor();
  expect(!(await p2.locator("body").innerText()).includes("You're all set"), "says all set");
  const r = run("work", "sync");
  expect(r.status !== 0 && r.stderr.includes('approved by the account "Bob"'), r.stdout + r.stderr);
  expect(cfg("work").mappings.length === 1, "the link is gone");
});
await step("Connect again, approved by Alice: the profile is linked and syncs as before", async () => {
  await p2.getByTestId("account-again").click();
  await approve(ALICE, await code(p2));
  await heading(p2, "You're all set");
  expect(!cfg("work").account_check, "still waiting");
  must("work", "sync");
  expect(JSON.stringify(cfg("work").mappings) === JSON.stringify(before.mappings), "mappings changed");
});
await step("an older version noted no account: connecting again in the same account raises nothing", async () => {
  const c = cfg("work");
  delete c.account_id;
  delete c.account_name;
  writeCfg("work", c);
  await revoke(ALICE, "work");
  const e = start("work", ["enroll", "--poll-interval", "1s"]);
  await e.approveAs(ALICE);
  expect((await e.done) === 0, e.out);
  must("work", "sync");
  expect(cfg("work").account_id, "the account was not noted");
});
await step("CLI without a terminal, --if-needed: approved by Bob it stops and changes nothing", async () => {
  await revoke(ALICE, "work");
  const e = start("work", ["enroll", "--if-needed", "--server", SERVER, "--poll-interval", "1s"]);
  await e.approveAs(BOB);
  expect((await e.done) !== 0, "exit 0: " + e.out);
  expect(/approved by the account "Bob"/.test(e.out), e.out);
  const again = run("work", "enroll", "--if-needed", "--server", SERVER);
  expect(again.status !== 0 && /nothing was changed/.test(again.stderr), again.stdout + again.stderr);
  expect(cfg("work").account_check && cfg("work").mappings.length === 1, "changed");
});
await step("CLI at a terminal asks, and 1 connects again", async () => {
  const e = start("work", ["enroll", "--poll-interval", "1s"], true);
  await e.says(/Type 1 or 2/);
  e.p.stdin.write("1\n");
  await e.approveAs(ALICE);
  expect((await e.done) === 0, e.out);
  must("work", "sync");
});
await step("CLI at a terminal, 2 goes on with the new account and gets its key", async () => {
  await revoke(ALICE, "work");
  const linked = cfg("work").mappings;
  const keys = path.join(home("cli2"));
  fs.cpSync(home("work"), keys, { recursive: true }); // on a copy: the next step needs the computer as it is
  const e = start("cli2", ["enroll", "--poll-interval", "1s"], true);
  await e.approveAs(BOB);
  await until("the command to end: " + e.out, () => e.code !== null);
  const again = start("cli2", ["enroll"], true);
  await again.says(/Type 1 or 2/);
  again.p.stdin.write("2\n");
  await again.says(/Choose 1 or 2/);
  again.p.stdin.write("1\n");
  await again.says(/ecovery key/);
  again.p.stdin.write(bobKey + "\n");
  expect((await again.done) === 0, again.out);
  expect(!cfg("cli2").mappings?.length && linked.length === 1 && !cfg("cli2").account_check, "not switched");
  expect(browserData("cli2") === data, "browser data changed");
});
await step("go on with Bob (hold): old profiles are unlinked, browser data stays, the key step is for Bob", async () => {
  await p2.reload();
  await p2.getByTestId("connect-again").click();
  await approve(BOB, await code(p2));
  await heading(p2, "Another account approved this computer");
  await p2.getByRole("button", { name: /Stop syncing them and go on/ }).click(); // a click alone does nothing
  expect(cfg("work").mappings.length === 1, "unlinked by a click");
  await hold(p2, /Stop syncing them and go on/);
  await heading(p2, "Unlock your encrypted profiles on this computer");
  await p2.getByTestId("approved-by").getByText("Bob").waitFor();
  expect(!cfg("work").mappings?.length, "still linked");
  expect(browserData("work") === data, "browser data changed");
  await p2.getByTestId("recovery-input").fill(bobKey);
  await p2.getByRole("button", { name: "Unlock" }).click();
  await heading(p2, "Choose what to sync");
});

console.log("##### H3 and H4: the key step");
seed("new");
gui("new", "--server", SERVER);
const p3 = await open("new");
await step("the key step names the account that approved, and Wrong account gets a new code", async () => {
  await approve(BOB, await code(p3));
  await p3.getByTestId("approved-by").getByText("Bob").waitFor();
  await p3.getByTestId("wrong-account").click();
  await approve(ALICE, await code(p3));
  await p3.getByTestId("approved-by").getByText("Alice").waitFor();
});
await step("removed while it waits for the key: the page says so and connects it again", async () => {
  await revoke(ALICE, "new");
  await heading(p3, "This computer was removed from your account");
  await p3.reload();
  await heading(p3, "This computer was removed from your account");
  await p3.getByTestId("connect-again").click();
  await approve(ALICE, await code(p3));
  await p3.getByTestId("choice-share").waitFor();
});
await step("CLI: removed while it waits, it says so and enroll --if-needed gets out", async () => {
  seed("waiting");
  const e = start("waiting", ["enroll", "--server", SERVER, "--poll-interval", "1s"]);
  await e.approveAs(ALICE);
  await e.says(/Waiting up to/);
  await revoke(ALICE, "waiting");
  await until("the waiting command to end", () => e.code !== null);
  expect(/removed from your account/.test(e.out), e.out);
  const id = cfg("waiting").device_id;
  const again = start("waiting", ["enroll", "--if-needed", "--server", SERVER, "--poll-interval", "1s"]);
  await again.approveAs(ALICE);
  await again.says(/Waiting up to/);
  expect(cfg("waiting").device_id !== id, "same device");
  again.p.kill("SIGTERM");
});

console.log("##### H7: the server has a new address");
// stands for an address someone else owns: it must never be given the login
const seen = [];
const stranger = http.createServer((req, res) => {
  let body = "";
  req.on("data", (d) => (body += d));
  req.on("end", () => {
    seen.push({ url: req.url, auth: req.headers.authorization ?? "", body });
    res.writeHead(404).end("no");
  });
});
await new Promise((r) => stranger.listen(0, "127.0.0.1", r));
const STRANGER = `http://127.0.0.1:${stranger.address().port}`;
const sent = () => seen.some((r) => r.auth || r.body.includes("fsr_") || r.url.includes("/api/token"));
await setUp("moved", ALICE, "Moved", aliceKey);
const old = cfg("moved");
gui("moved");
const p4 = await open("moved", "/settings");
await step("Change address: a wrong one gets no login, and nothing changes", async () => {
  const was = JSON.stringify(cfg("moved"));
  await p4.getByTestId("change-server").click();
  await p4.getByLabel("New server address").fill(STRANGER);
  await p4.getByRole("button", { name: "Continue" }).click();
  await p4.getByText(`Could not reach ${STRANGER}.`).waitFor();
  expect(seen.length && !sent(), "sent: " + JSON.stringify(seen));
  expect(JSON.stringify(cfg("moved")) === was, "changed");
});
await step("http to another computer stays refused", async () => {
  await p4.getByLabel("New server address").fill("http://example.org");
  await p4.getByRole("button", { name: "Continue" }).click();
  await p4.getByText("is not a server address foxsync can use").waitFor();
  expect(cfg("moved").server === SERVER, "changed");
});
await step("gui --server and enroll --server say the address was not changed", async () => {
  expect(/was not changed/.test(must("moved", "gui", "--no-open", "--server", NEW_ADDRESS)), "gui says nothing");
  const r = run("moved", "enroll", "--server", STRANGER);
  expect(r.status === 0 && /was not changed/.test(r.stdout), r.stdout + r.stderr);
  expect(cfg("moved").server === SERVER, "changed");
});
await step("Change address: approved at the new address, profiles and keys stay and it syncs", async () => {
  await p4.getByLabel("New server address").fill(NEW_ADDRESS);
  await p4.getByRole("button", { name: "Continue" }).click();
  const c = await code(p4);
  await p4.getByText("listed twice").waitFor();
  expect(cfg("moved").server === SERVER, "changed before the approval");
  await approve(ALICE, c);
  await until("the new address in the settings page", async () => cfg("moved").server === NEW_ADDRESS && (await p4.getByTestId("change-server").count()) === 1);
  expect(JSON.stringify(cfg("moved").mappings) === JSON.stringify(old.mappings) && cfg("moved").device_id !== old.device_id, "not as expected");
  must("moved", "sync");
});
await step("CLI: enroll --server <new> offers the move at a terminal, without --force", async () => {
  const e = start("moved", ["enroll", "--server", SERVER, "--poll-interval", "1s"], true);
  await e.says(/Move it to the new address\?/);
  e.p.stdin.write("y\n");
  await e.approveAs(ALICE);
  expect((await e.done) === 0, e.out);
  expect(cfg("moved").server === SERVER, cfg("moved").server);
  must("moved", "sync");
});

console.log("##### a page on another website cannot start any of it");
await step("the setup routes refuse other origins, forms and calls without the token", async () => {
  const u = new URL(sessions.moved);
  const token = JSON.parse(fs.readFileSync(path.join(home("moved"), ".local/share/foxsync/ui-session.json"), "utf8")).url.split("#t=")[1];
  const was = JSON.stringify(cfg("moved"));
  seen.length = 0;
  for (const route of ["start", "again", "change-server", "cancel", "use-account"]) {
    const call = async (h) => (await fetch(`http://${u.host}/local-api/setup/${route}`, { method: "POST", headers: h, body: JSON.stringify({ server: STRANGER }) })).status;
    const json = { "content-type": "application/json" }, auth = { authorization: "Bearer " + token };
    for (const [h, want] of [
      [json, 401],
      [{ ...json, ...auth, origin: "https://evil.example" }, 403],
      [{ ...json, ...auth, "sec-fetch-site": "cross-site" }, 403],
      [{ ...auth, "content-type": "text/plain" }, 415],
    ]) {
      const got = await call(h);
      expect(got === want, `${route} ${JSON.stringify(Object.keys(h))}: ${got}, want ${want}`);
    }
  }
  expect(!seen.length && JSON.stringify(cfg("moved")) === was, "something happened");
});

for (const p of pages) if (p.errors.length) await step("page errors", async () => expect(false, p.errors.join(" | ")));
for (const p of procs) if (p.exitCode === null) p.kill("SIGTERM");
stranger.close();
await browser.close();
console.log(`== ${pass} passed, ${fail} failed`);
process.exit(fail ? 1 : 0);
