// The second way of sending: smtp2go's HTTP API (mailApi.ts). smtp2go is made up here, behind an injected fetch:
// nothing leaves this process. All addresses and keys are invented.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { sendMail, setMailTransportForTests } from "../../src/mail";
import { REGIONS, judge, sendUrl, setMailFetchForTests } from "../../src/mailApi";
import { HOLD_PAUSES_MS, MAX_TRIES } from "../../src/mailQueue";
import { open } from "../../src/secretbox";
import { ADMIN, call, freshEmail, jsonOf, type TestEnv } from "./helpers";
import { all, env, fakeMail, freshKit, invite, list, one, q, run, sent, smtp, PASSWORD, A } from "./invitekit";

const KEY = "api-" + "0123456789abcdef".repeat(2);
const OTHER_API_KEY = "api-" + "f".repeat(32);

interface Seen {
  url: string;
  init: RequestInit;
  body: any;
}
let seen: Seen[] = [];
/** what the made-up service answers to one request; default: taken */
let answer: (s: Seen) => Response | Promise<Response>;
const taken = () => Response.json({ request_id: "r", data: { succeeded: 1, failed: 0, failures: [], email_id: "x" } });
const error = (status: number, code: string, text: string, field?: string) =>
  Response.json({ request_id: "r", data: { error_code: code, error: text, ...(field ? { field_validation_errors: { fieldname: field, message: text } } : {}) } }, { status });
/** 200 although nothing was sent */
const failed = (why: string) => Response.json({ request_id: "r", data: { succeeded: 0, failed: 1, failures: [why] } });

const logged: string[] = [];
freshKit();
beforeEach(async () => {
  await q("DELETE FROM audit_log").run();
  seen = [];
  answer = taken;
  logged.length = 0;
  for (const m of ["log", "info", "warn", "error", "debug"] as const) vi.spyOn(console, m).mockImplementation((...a) => void logged.push(a.map(String).join(" ")));
  setMailFetchForTests((async (input: RequestInfo | URL, init?: RequestInit) => {
    const s = { url: String(input), init: init!, body: JSON.parse(String(init!.body)) };
    seen.push(s);
    return answer(s);
  }) as typeof fetch);
});
afterEach(() => {
  setMailFetchForTests(null);
  vi.restoreAllMocks();
});

const api = { method: "api", api_key: KEY, from_name: "foxsync", from_address: "foxsync@example.org", per_minute: 100, per_hour: 2000 };
const smtpSettings = { method: "smtp", host: "smtp.example.org", port: 465, username: "alice@example.org", password: PASSWORD, from_name: "foxsync", from_address: "foxsync@example.org", per_minute: 100, per_hour: 2000 };
const put = (json: object, e: TestEnv = env()) => call(`${A}/mail`, { method: "PUT", as: ADMIN, json }, e);
const save = async (json: object = api) => {
  const r = await put(json);
  expect(r.status).toBe(200);
  return jsonOf(r);
};
const get = async (e: TestEnv = env()) => jsonOf(await call(`${A}/mail`, { as: ADMIN }, e));
const test = async (e: TestEnv = env()) => jsonOf(await call(`${A}/mail/test`, { method: "POST", as: ADMIN, json: {} }, e));
const stored = () => one("SELECT * FROM mail_settings");
const audit = async () => (await all("SELECT detail FROM audit_log WHERE action = 'mail.update' ORDER BY id")).map((r) => JSON.parse(r.detail));
const people = (n: number) => Array.from({ length: n }, () => ({ email: freshEmail("api") }));
const rows = () => all("SELECT email, mail_state, mail_tries, mail_error FROM invites ORDER BY created_at, email");
/** lets every pause and window pass */
const later = async (ms: number) => {
  await q("UPDATE invites SET mail_next_at = mail_next_at - ?1, claimed_at = claimed_at - ?1", ms).run();
  await q("UPDATE mail_sends SET at = at - ?1", ms).run();
  await q("UPDATE mail_settings SET hold_until = hold_until - ?1", ms).run();
};

describe("the request", () => {
  it("is what smtp2go documents: https to a fixed host, the key in a header, no redirects, a time limit", async () => {
    await save();
    expect(await test()).toMatchObject({ ok: true, to: ADMIN });
    const s = seen[0]!;
    expect(s.url).toBe("https://eu-api.smtp2go.com/v3/email/send");
    expect(s.init.method).toBe("POST");
    expect(s.init.redirect).toBe("manual");
    expect(s.init.signal).toBeInstanceOf(AbortSignal);
    expect(new Headers(s.init.headers).get("x-smtp2go-api-key")).toBe(KEY);
    expect(s.body).toEqual({
      sender: '"foxsync" <foxsync@example.org>',
      to: [ADMIN],
      subject: "foxsync test mail",
      text_body: expect.stringContaining("test mail"),
      custom_headers: [{ header: "Auto-Submitted", value: "auto-generated" }],
      fastaccept: false,
    });
    expect((await get()).last_test).toMatchObject({ ok: true });
  });

  it.each(Object.entries(REGIONS))("region %s goes to %s", async (region, host) => {
    await save({ ...api, api_region: region });
    await test();
    expect(seen[0]!.url).toBe(host + "/v3/email/send");
  });

  it("no region, and nothing else that is typed, chooses the host", async () => {
    for (const api_region of ["evil.example.org", "__proto__", "toString", "", 5, null])
      expect(await jsonOf(await put({ ...api, api_region }))).toEqual({ error: "invalid_region" });
    await save({ ...api, host: "evil.example.org", url: "https://evil.example.org", api_url: "https://evil.example.org" });
    await test();
    expect(new URL(seen[0]!.url).host).toBe("eu-api.smtp2go.com");
  });

  it("the address for local test servers counts only with the development sign-in, and only for this machine", () => {
    const dev = { DEV_BYPASS_ACCESS: "true", DEV_BYPASS_LOCAL_ONLY: "this-is-a-local-dev-server", ACCESS_AUD: "" };
    const url = (vars: object) => sendUrl(vars as unknown as Env, "eu");
    expect(url({ ...dev, MAIL_API_TEST_URL: "http://127.0.0.1:1234" })).toBe("http://127.0.0.1:1234/v3/email/send");
    const real = "https://eu-api.smtp2go.com/v3/email/send";
    expect(url({ MAIL_API_TEST_URL: "http://127.0.0.1:1234" })).toBe(real);
    expect(url({ ...dev, ACCESS_AUD: "aud", MAIL_API_TEST_URL: "http://127.0.0.1:1234" })).toBe(real);
    for (const bad of ["https://evil.example.org", "http://127.0.0.1.evil.example.org:1", "http://127.0.0.1:1@evil.example.org", "http://127.0.0.1:1/x"])
      expect(url({ ...dev, MAIL_API_TEST_URL: bad })).toBe(real);
  });

  it("a sender name cannot name a second address", async () => {
    await save({ ...api, from_name: 'x" <eve@example.org>, "y' });
    await test();
    expect(seen[0]!.body.sender).toMatch(/^"[^"<>,;]*" <foxsync@example.org>$/);
  });
});

describe("the key", () => {
  it("is sealed, and in no answer, audit line, log or error", async () => {
    const texts = [JSON.stringify(await save())];
    answer = () => error(401, "E_ApiResponseCodes.API_EXCEPTION", "the key " + KEY + " is not valid");
    texts.push(JSON.stringify(await test()), JSON.stringify(await get()), JSON.stringify(await list()));
    const row = await stored();
    expect(row.api_key_box).toMatch(/^v1\./);
    expect(await open(env() as unknown as Env, "smtp", "api_key", ["smtp2go"], row.api_key_box)).toBe(KEY);
    // the box of a key is not the box of a password
    await expect(open(env() as unknown as Env, "smtp", "password", ["smtp2go"], row.api_key_box)).rejects.toMatchObject({ code: "invalid_box" });
    texts.push(JSON.stringify(row), JSON.stringify(await all("SELECT * FROM audit_log")), logged.join("\n"));
    for (const t of texts) expect(t).not.toContain(KEY.slice(4));
    expect(await get()).toMatchObject({ method: "api", has_api_key: true, api_key_needed: false, has_password: false, api_region: "eu" });
  });

  it.each(["short", "api-", "api-abc", "api-" + "a".repeat(32) + "\r\nX: 1", 7, "x".repeat(200)])("refuses %j", async (api_key) => {
    expect(await jsonOf(await put({ ...api, api_key }))).toEqual({ error: "invalid_api_key" });
    expect(await all("SELECT * FROM mail_settings")).toEqual([]);
  });

  it("is needed once, and again after SETTINGS_KEY was changed", async () => {
    const { api_key: _, ...without } = api;
    expect(await jsonOf(await put(without))).toEqual({ error: "api_key_required" });
    await save();
    const before = (await stored()).api_key_box;
    await save({ ...without, api_region: "us" });
    expect((await stored()).api_key_box).toBe(before);
    const other = env({ SETTINGS_KEY: btoa("o".repeat(32)) });
    expect(await get(other)).toMatchObject({ api_key_needed: true, password_needed: false });
    expect(await test(other)).toEqual({ error: "settings_key_changed" });
    expect((await list("", other)).mail_stopped).toBe("settings_key_changed");
    expect(await jsonOf(await call(`${A}/settings-key`, { as: ADMIN }, other))).toMatchObject({ password_locked_with_another: true });
  });
});

describe("changing the way of sending", () => {
  it("keeps the other way's settings, asks for no secret that stays where it was typed for, and removing removes both", async () => {
    await save(smtpSettings);
    const password = (await stored()).password_box;
    await save(api);
    expect(await get()).toMatchObject({ method: "api", host: "smtp.example.org", username: "alice@example.org", has_password: true, has_api_key: true });
    expect((await stored()).password_box).toBe(password);
    fakeMail();
    await test();
    expect([seen.length, smtp.mails.length]).toEqual([1, 0]);

    const { password: _, ...noPassword } = smtpSettings;
    // back to the server it was typed for: not asked; to another one: asked
    for (const change of [{ host: "evil.example.org" }, { port: 587 }, { username: "eve@example.org" }])
      expect(await jsonOf(await put({ ...noPassword, ...change }))).toEqual({ error: "password_required" });
    await save(noPassword);
    expect(await get()).toMatchObject({ method: "smtp", has_api_key: true, last_test: null });
    await test();
    expect([seen.length, smtp.mails.length]).toEqual([1, 1]);

    const { api_key: _k, ...noKey } = api;
    await save(noKey);
    await test();
    expect(new Headers(seen[1]!.init.headers).get("x-smtp2go-api-key")).toBe(KEY);
    await save({ ...noKey, api_key: OTHER_API_KEY });
    await test();
    expect(new Headers(seen[2]!.init.headers).get("x-smtp2go-api-key")).toBe(OTHER_API_KEY);

    await call(`${A}/mail`, { method: "DELETE", as: ADMIN, json: {} }, env());
    expect(await all("SELECT * FROM mail_settings")).toEqual([]);
    expect(await jsonOf(await put(noKey))).toEqual({ error: "api_key_required" });
    expect(await jsonOf(await put(noPassword))).toEqual({ error: "password_required" });
  });

  it("is in the audit log, without secrets; a request without a way keeps the saved one", async () => {
    await save(api);
    const { method: _, api_key: _k, ...plain } = api;
    await save(plain);
    expect((await stored()).method).toBe("api");
    expect(await audit()).toEqual([
      { method: "api", region: "eu", key_changed: "yes" },
      { method: "api", region: "eu", key_changed: "no" },
    ]);
    expect(await jsonOf(await put({ ...api, method: "sms" }))).toEqual({ error: "invalid_method" });
  });

  it("starts a stopped queue and forgets the last test", async () => {
    await save(api);
    answer = () => error(401, "E_ApiResponseCodes.API_EXCEPTION", "no");
    await test();
    await invite(people(1));
    await run();
    expect((await list()).mail_stopped).toBe("login:401");
    await save(smtpSettings);
    expect(await get()).toMatchObject({ last_test: null, queue: { stopped: null } });
  });
});

describe("the answers", () => {
  it.each([
    ["a key that is not valid", () => error(401, "E_ApiResponseCodes.API_EXCEPTION", "no"), "login", "refused the API key"],
    ["a key without permission", () => error(400, "E_ApiResponseCodes.ENDPOINT_PERMISSION_DENIED", "You do not have permission to access this API endpoint"), "login", "/email/send"],
    ["a sender that is not verified", () => error(400, "E_ApiResponseCodes.NON_VALIDATING_IN_PAYLOAD", "The sender domain is not verified", "sender"), "sender_refused", "Verified Senders"],
    ["a sender not verified, told as a failure", () => failed("From address not verified"), "sender_refused", "Verified Senders"],
    ["an address refused", () => failed("quota@example.org was rejected"), "recipient_refused", "did not take the mail"],
    ["success 0 without a reason", () => Response.json({ data: { succeeded: 0, failed: 0 } }), "recipient_refused", "did not take the mail"],
    ["too many requests", () => new Response("", { status: 429 }), "limit", "tried again"],
    ["the key's own rate limit", () => error(400, "E_ApiResponseCodes.API_EXCEPTION", "API key ratelimit exceeded"), "limit", "tried again"],
    ["their server error", () => new Response("<html>", { status: 503 }), "refused", "could not be reached"],
    ["a redirect", () => new Response(null, { status: 302, headers: { location: "https://evil.example.org" } }), "protocol", "unexpected"],
    ["a 200 that says nothing", () => new Response("ok"), "protocol", "unexpected"],
  ])("%s", async (_name, make, code, text) => {
    await save();
    answer = make;
    const r = await test();
    expect(r).toMatchObject({ ok: false, error: code });
    expect(r.message).toContain(text);
    expect(seen.length).toBe(1);
    expect((await get()).last_test).toMatchObject({ ok: false, error: code, message: r.message });
  });

  it("no connection and no answer in time", async () => {
    await save();
    answer = () => Promise.reject(new TypeError("fetch failed"));
    expect(await test()).toMatchObject({ error: "refused", smtp_code: null });
    answer = () => Promise.reject(new DOMException("slow", "TimeoutError"));
    expect(await test()).toMatchObject({ error: "timeout" });
  });

  it("only an answer that says it was taken is a success", () => {
    expect(judge(200, JSON.stringify({ data: { succeeded: 1, failed: 0, email_id: "a" } }))).toEqual({ ok: true });
    for (const body of ["", "null", "[]", "{}", JSON.stringify({ data: { succeeded: 1, failed: 1 } }), JSON.stringify({ data: { email_id: "a", failures: ["x"] } })])
      expect(judge(200, body).ok).toBe(false);
  });

  it("sendMail answers one result for each mail", async () => {
    await save();
    answer = (s) => (s.body.to[0] === "bob@example.org" ? failed("rejected") : taken());
    const mails = ["alice@example.org", "bob@example.org"].map((to) => ({ to, subject: "s", text: "t" }));
    expect(await sendMail(env() as unknown as Env, mails)).toEqual([
      { to: "alice@example.org", ok: true },
      { to: "bob@example.org", ok: false, error: "recipient_refused", code: 200 },
    ]);
  });
});

describe("the queue", () => {
  it("sends each invitation once", async () => {
    await save();
    await invite(people(23));
    for (let i = 0; i < 3; i++) await run();
    expect(seen.length).toBe(23);
    expect(new Set(seen.map((s) => s.body.to[0])).size).toBe(23);
    expect((await rows()).every((r) => r.mail_state === "sent")).toBe(true);
  });

  it("one address refused: that mail fails at once, the others go on", async () => {
    await save();
    let n = 0;
    answer = () => (++n === 2 ? failed("recipient rejected") : taken());
    await invite(people(4));
    await run();
    expect((await rows()).map((r) => r.mail_state).sort()).toEqual(["failed", "sent", "sent", "sent"]);
    expect((await rows()).find((r) => r.mail_state === "failed")!.mail_error).toBe("recipient_refused:200");
  });

  it.each([
    ["key", () => error(401, "x", "no"), "login:401"],
    ["sender", () => failed("sender domain is not verified"), "sender_refused:200"],
  ])("a refused %s stops the whole queue after one request, and no mail loses a try", async (_n, make, why) => {
    await save();
    answer = make;
    await invite(people(12));
    for (let i = 0; i < 3; i++) await run();
    expect(seen.length).toBe(1);
    expect((await list()).mail_stopped).toBe(why);
    expect((await rows()).every((r) => r.mail_state === "queued" && r.mail_tries === 0)).toBe(true);
    expect(await all("SELECT * FROM mail_sends")).toEqual([]);
  });

  it.each([
    ["no connection", () => Promise.reject(new TypeError("fetch failed")), "refused"],
    ["a server error", () => new Response("", { status: 502 }), "refused:502"],
    ["a limit", () => new Response("", { status: 429 }), "limit:429"],
  ])("%s holds the queue, and everything goes when it is over", async (_n, make, why) => {
    await save();
    answer = make;
    await invite(people(3));
    for (let i = 0; i < 6; i++) {
      await run();
      await later(HOLD_PAUSES_MS.at(-1)!);
    }
    expect(seen.length).toBe(6);
    expect((await stored()).hold_error).toBe(why);
    expect((await rows()).every((r) => r.mail_state === "queued" && r.mail_tries === 0)).toBe(true);
    answer = taken;
    await run();
    expect((await rows()).every((r) => r.mail_state === "sent")).toBe(true);
    expect((await list()).mail_held).toBeNull();
  });

  it("no answer in time: the mail may be there, so it has few tries, and the queue waits after each", async () => {
    await save();
    answer = () => Promise.reject(new DOMException("slow", "TimeoutError"));
    await invite(people(1));
    await run();
    expect((await rows())[0]).toMatchObject({ mail_state: "queued", mail_tries: 1, mail_error: "timeout" });
    expect((await list()).mail_held).toMatchObject({ error: "timeout" });
    await run();
    expect(seen.length).toBe(1);
    for (let i = 0; i < MAX_TRIES + 2; i++) {
      await later(24 * 3_600_000);
      await run();
    }
    expect(seen.length).toBe(MAX_TRIES);
    expect((await rows())[0]).toMatchObject({ mail_state: "failed" });
  });

  it("keeps to the mails an hour", async () => {
    await save({ ...api, per_hour: 2 });
    await invite(people(5));
    await run();
    await run();
    expect(seen.length).toBe(2);
  });
});

describe("who to ask", () => {
  const ask = "helpdesk@example.org";
  it.each([
    ["api", () => seen.map((s) => s.body.text_body as string)],
    ["smtp", () => sent().map((m) => m.text.replace(/\r\n/g, "\n"))],
  ])("is in the invitation sent by %s, and its line is left out when empty", async (way, texts) => {
    const settings = way === "api" ? api : smtpSettings;
    fakeMail();
    await save({ ...settings, who_to_ask: `  ${ask}  ` });
    await invite(people(1));
    await run();
    expect(texts().at(-1)).toContain(`\nQuestions? Ask ${ask}.\n`);
    await save({ ...settings, who_to_ask: "Bob in room 2." });
    await invite(people(1));
    await run();
    expect(texts().at(-1)).toContain("Questions? Ask Bob in room 2.\n");
    await save({ ...settings, who_to_ask: "" });
    await invite(people(1));
    await run();
    expect(texts().at(-1)).not.toContain("Questions?");
  });

  it("is one line of limited length, kept when a request leaves it out", async () => {
    for (const who_to_ask of ["a\nb", "x".repeat(201), 5]) expect(await jsonOf(await put({ ...api, who_to_ask }))).toEqual({ error: "invalid_who_to_ask" });
    await save({ ...api, who_to_ask: "x".repeat(200) });
    await save(api);
    expect((await get()).who_to_ask).toBe("x".repeat(200));
  });
});

it("the invitations page knows which way is used", async () => {
  await save();
  expect((await list()).mail_method).toBe("api");
  await save(smtpSettings);
  expect((await list()).mail_method).toBe("smtp");
  setMailTransportForTests(null);
});
