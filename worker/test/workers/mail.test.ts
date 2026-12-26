// Mail settings through the website's routes, sendMail and the test mail. The mail server is made up (lib/fakesmtp.ts);
// all addresses and secrets here are invented.
import { env } from "cloudflare:workers";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { putMail, sendMail, setMailTransportForTests } from "../../src/mail";
import { open } from "../../src/secretbox";
import { ADMIN, baseEnv, call, enrollDevice, ensureAccount, freshEmail, jsonOf, type TestEnv } from "./helpers";
import { FakeSmtp, type FakeOptions } from "../lib/fakesmtp";

const KEY = btoa("k".repeat(32));
const OTHER_KEY = btoa("o".repeat(32));
const PASSWORD = "made-up mail password";
const withKey = (k: string | undefined = KEY) => new Proxy(baseEnv(), { get: (t, p) => (p === "SETTINGS_KEY" ? k : Reflect.get(t, p)) }) as TestEnv;
const q = (sql: string, ...v: unknown[]) => env.DB.prepare(sql).bind(...v);

const settings = { host: "smtp.example.org", port: 465, username: "alice@example.org", password: PASSWORD, from_name: "foxsync", from_address: "foxsync@example.org" };
const put = (json: unknown, e = withKey(), as = ADMIN) => call("/app/api/admin/mail", { method: "PUT", as, json }, e);
const get = async (e = withKey()) => (await call("/app/api/admin/mail", { as: ADMIN }, e)).text();
const test = (e = withKey()) => call("/app/api/admin/mail/test", { method: "POST", as: ADMIN, json: {} }, e);

let server: FakeSmtp;
function fake(o: FakeOptions = {}) {
  server = new FakeSmtp({ password: PASSWORD, ...o });
  setMailTransportForTests(server.transport);
  return server;
}
const logged: string[] = [];
beforeEach(async () => {
  await q("DELETE FROM mail_settings").run();
  await q("DELETE FROM audit_log").run();
  logged.length = 0;
  for (const m of ["log", "info", "warn", "error", "debug"] as const) vi.spyOn(console, m).mockImplementation((...a) => void logged.push(a.map(String).join(" ")));
  fake();
});
afterEach(() => {
  setMailTransportForTests(null);
  vi.restoreAllMocks();
});

const audit = async () => (await q("SELECT action, actor_email, target, detail FROM audit_log WHERE action LIKE 'mail.%' ORDER BY id").all<Record<string, string>>()).results;
const stored = () => q("SELECT * FROM mail_settings").first<Record<string, unknown>>();

describe("who may", () => {
  it("only an administrator, only from the website's own pages", async () => {
    const user = freshEmail("mail");
    await ensureAccount(user);
    const dev = await enrollDevice("d", ADMIN);
    for (const [method, path] of [["GET", ""], ["PUT", ""], ["POST", "/test"], ["DELETE", ""]] as const) {
      const init = { method, ...(method === "GET" ? {} : { json: settings }) };
      expect((await call("/app/api/admin/mail" + path, { ...init, as: user }, withKey())).status).toBe(403);
      expect((await call("/api/admin/mail" + path, { ...init, token: dev.access }, withKey())).status).toBe(404);
      if (method !== "GET")
        expect((await call("/app/api/admin/mail" + path, { ...init, as: ADMIN, headers: { origin: "https://evil.example.org" } }, withKey())).status).toBe(403);
    }
    expect(await stored()).toBeNull();
  });
});

describe("the settings", () => {
  it("are empty at first", async () => {
    expect(JSON.parse(await get())).toMatchObject({ configured: false, has_password: false, port: 465, per_minute: 20, per_hour: 200, per_day: 500, secret_missing: false, last_test: null });
  });

  it("are saved with the password sealed, and the password is in no answer, audit line or log", async () => {
    const r = await put(settings);
    expect(r.status).toBe(200);
    const texts = [await r.text(), await get(), await (await test()).text(), await get()];
    const row = await stored();
    expect(row!.password_box).toMatch(/^v1\./);
    texts.push(JSON.stringify(row), JSON.stringify(await audit()), logged.join("\n"));
    for (const t of texts) {
      expect(t).not.toContain(PASSWORD);
      expect(t).not.toContain(btoa(PASSWORD));
    }
    expect(JSON.parse(texts[1]!)).toMatchObject({ configured: true, has_password: true, password_needed: false, host: "smtp.example.org", username: "alice@example.org" });
    expect((await audit())[0]).toMatchObject({ action: "mail.update", actor_email: ADMIN });
    expect(JSON.parse((await audit())[0]!.detail!)).toEqual({ host: "smtp.example.org", port: 465, username: "alice@example.org", password_changed: "yes" });
  });

  it("the stored password opens only for the server it was typed for", async () => {
    await put(settings);
    const box = (await stored())!.password_box as string;
    const e = withKey() as unknown as Env;
    expect(await open(e, "smtp", "password", ["smtp.example.org", 465, "alice@example.org"], box)).toBe(PASSWORD);
    for (const ctx of [["evil.example.org", 465, "alice@example.org"], ["smtp.example.org", 587, "alice@example.org"], ["smtp.example.org", 465, "eve@example.org"]])
      await expect(open(e, "smtp", "password", ctx, box)).rejects.toMatchObject({ code: "invalid_box" });
    // somebody who can change the database cannot point the password at another server either
    await q("UPDATE mail_settings SET host = 'evil.example.org'").run();
    const res = await test();
    expect(res.status).toBe(409);
    expect(server.connections).toBe(0);
  });

  it("another server, port or user name needs the password again; other changes keep it", async () => {
    await put(settings);
    const { password: _, ...rest } = settings;
    for (const change of [{ host: "evil.example.org" }, { port: 587 }, { username: "eve@example.org" }]) {
      for (const password of [undefined, ""]) {
        const r = await put({ ...rest, ...change, password });
        expect(r.status).toBe(400);
        expect(await jsonOf(r)).toEqual({ error: "password_required" });
      }
    }
    const before = (await stored())!.password_box;
    expect((await put({ ...rest, from_name: "Sync på jobben", per_hour: 30 })).status).toBe(200);
    expect(await stored()).toMatchObject({ host: "smtp.example.org", password_box: before, from_name: "Sync på jobben", per_hour: 30 });
    expect(JSON.parse((await audit()).at(-1)!.detail!).password_changed).toBe("no");
  });

  it.each([
    "127.0.0.1", "10.1.2.3", "192.168.0.10", "169.254.169.254", "2130706433", "0x7f000001", "::1", "[fd00::1]", "localhost",
    "mail.localhost", "mail.local", "mail.internal", "mail.lan", "mail.home.arpa", "mailserver", "smtp.example.org:2525", "a@smtp.example.org", 5, null,
  ])("refuses the server %j", async (host) => {
    const r = await put({ ...settings, host });
    expect(r.status).toBe(400);
    expect(await jsonOf(r)).toEqual({ error: "invalid_host" });
    expect(await stored()).toBeNull();
  });

  it("refuses its own host name", async () => {
    const url = new URL("https://sync.example.org/app/api/admin/mail");
    const req = new Request(url, { method: "PUT", headers: { "content-type": "application/json" }, body: JSON.stringify({ ...settings, host: "Sync.Example.Org" }) });
    await expect(putMail(req, withKey() as unknown as Env, url, { email: ADMIN, account: null, isAdmin: true, signup: "none" })).rejects.toMatchObject({ code: "invalid_host" });
  });

  it.each([
    [{ port: 25 }, "invalid_port"],
    [{ port: 2525 }, "invalid_port"],
    [{ port: "465" }, "invalid_port"],
    [{ username: "" }, "invalid_username"],
    [{ username: "a\r\nb" }, "invalid_username"],
    [{ username: "x".repeat(255) }, "invalid_username"],
    [{ password: "a\0b" }, "invalid_password"],
    [{ password: "x".repeat(257) }, "invalid_password"],
    [{ password: 7 }, "invalid_password"],
    [{ from_name: "a\nBcc: eve@example.org" }, "invalid_from_name"],
    [{ from_name: "x".repeat(101) }, "invalid_from_name"],
    [{ from_address: "a@example.org, eve@example.org" }, "invalid_from_address"],
    [{ from_address: "a@example.org>\r\nRCPT TO:<eve@example.org" }, "invalid_from_address"],
    [{ from_address: "bjørn@example.org" }, "non_ascii_address"],
    [{ per_minute: 0 }, "invalid_limit"],
    [{ per_hour: 1.5 }, "invalid_limit"],
    [{ per_day: 1e9 }, "invalid_limit"],
  ])("refuses %j", async (change, error) => {
    const r = await put({ ...settings, ...change });
    expect(r.status).toBe(400);
    expect(await jsonOf(r)).toEqual({ error });
    expect(await stored()).toBeNull();
  });

  it("say when the Worker secret is missing or was changed", async () => {
    expect(JSON.parse(await get(withKey("")))).toMatchObject({ secret_missing: true });
    expect(JSON.parse(await get(withKey("short")))).toMatchObject({ secret_missing: true });
    const r = await put(settings, withKey(""));
    expect([r.status, await jsonOf(r)]).toEqual([409, { error: "no_settings_key" }]);
    await put(settings);
    expect(JSON.parse(await get(withKey(OTHER_KEY)))).toMatchObject({ secret_missing: false, password_needed: true });
    const t = await test(withKey(OTHER_KEY));
    expect([t.status, await jsonOf(t)]).toEqual([409, { error: "settings_key_changed" }]);
  });

  it("can be removed", async () => {
    await put(settings);
    const r = await call("/app/api/admin/mail", { method: "DELETE", as: ADMIN, json: {} }, withKey());
    expect(await jsonOf(r)).toEqual({ ok: true, removed: true });
    expect(await stored()).toBeNull();
    expect((await audit()).map((a) => a.action)).toEqual(["mail.update", "mail.delete"]);
    expect((await test()).status).toBe(404);
  });
});

describe("the test mail", () => {
  it("goes to the signed-in administrator only, whatever the request says", async () => {
    await put(settings);
    const r = await call("/app/api/admin/mail/test", { method: "POST", as: ADMIN, json: { to: "eve@example.org" } }, withKey());
    expect(await jsonOf(r)).toEqual({ ok: true, error: null, smtp_code: null, message: null, to: ADMIN });
    expect(server.mails.map((m) => m.to)).toEqual([ADMIN]);
    expect(JSON.parse(await get()).last_test).toMatchObject({ ok: true, error: null });
    expect(JSON.parse((await audit()).at(-1)!.detail!)).toEqual({ ok: true, error: null, smtp_code: null });
  });

  it("tells what to do, never what the other side said", async () => {
    await put(settings);
    fake({ password: "another" });
    const text = await (await test()).text();
    expect(JSON.parse(text)).toMatchObject({ ok: false, error: "login", smtp_code: 535 });
    expect(JSON.parse(text).message).toContain("refused the user name or password");
    expect(text).not.toContain("credentials");
    expect(JSON.parse(await get()).last_test).toMatchObject({ ok: false, error: "login", smtp_code: 535 });
  });

  it("at most 5 in 10 minutes, also all at once", async () => {
    await put(settings);
    const all = await Promise.all(Array.from({ length: 8 }, () => test()));
    expect(all.map((r) => r.status).sort()).toEqual([200, 200, 200, 200, 200, 429, 429, 429]);
    expect((await test()).status).toBe(429);
    await q("UPDATE audit_log SET at = at - 600001 WHERE action = 'mail.test'").run();
    expect((await test()).status).toBe(200);
  });
});

describe("sendMail", () => {
  const mails = (n: number) => Array.from({ length: n }, (_, i) => ({ to: `p${i}@example.org`, subject: "Hei på deg", text: "Blåbær\n" }));
  const e = () => withKey() as unknown as Env;

  it("says when nothing is set up", async () => {
    expect(await sendMail(e(), mails(1))).toEqual([{ to: "p0@example.org", ok: false, error: "not_configured" }]);
    await put(settings);
    expect(await sendMail(withKey("") as unknown as Env, mails(1))).toEqual([{ to: "p0@example.org", ok: false, error: "no_settings_key" }]);
    expect(server.connections).toBe(0);
  });

  it("sends ten over one connection, in order", async () => {
    await put(settings);
    const r = await sendMail(e(), mails(23));
    expect(r).toEqual(mails(23).map((m) => ({ to: m.to, ok: true })));
    expect(server.connections).toBe(3);
    expect(server.mails).toHaveLength(23);
  });

  it("does not try a refused password again for each batch", async () => {
    await put(settings);
    fake({ password: "another" });
    const r = await sendMail(e(), mails(25));
    expect(r).toHaveLength(25);
    expect(r.every((x) => !x.ok && x.error === "login" && x.code === 535)).toBe(true);
    expect(server.connections).toBe(1);
  });
});
