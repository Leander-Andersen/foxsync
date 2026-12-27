// The mail queue over the invitations: once each, growing pauses, an end, limits, and what happens when a run is
// interrupted. The mail server is made up (lib/fakesmtp.ts).
import { env } from "cloudflare:workers";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { setMailTransportForTests } from "../../src/mail";
import { HOLD_PAUSES_MS, MAX_TRIES, RETRY_PAUSES_MS, STALE_MS, runMailQueue, type Compose } from "../../src/mailQueue";
import { ADMIN, baseEnv, call, type TestEnv } from "./helpers";
import { FakeSmtp, type FakeOptions } from "../lib/fakesmtp";

const KEY = btoa("k".repeat(32));
const PASSWORD = "made-up mail password";
const e = () => new Proxy(baseEnv(), { get: (t, p) => (p === "SETTINGS_KEY" ? KEY : Reflect.get(t, p)) }) as TestEnv;
const q = (sql: string, ...v: unknown[]) => env.DB.prepare(sql).bind(...v);
const compose: Compose = (r) => ({ subject: "Invitation", text: `Hello ${r.name ?? r.email}` });
const run = (o?: { waitForList?: boolean }) => runMailQueue(e() as unknown as Env, Date.now() + 60_000, compose, o);
const settings = { host: "smtp.example.org", port: 465, username: "alice@example.org", password: PASSWORD, from_name: "foxsync", from_address: "foxsync@example.org", per_minute: 100 };
const save = async (more: object = {}) => expect((await call("/app/api/admin/mail", { method: "PUT", as: ADMIN, json: { ...settings, ...more } }, e())).status).toBe(200);

let server: FakeSmtp;
function fake(o: FakeOptions = {}) {
  server = new FakeSmtp({ password: PASSWORD, ...o });
  setMailTransportForTests(server.transport);
}

async function invite(n: number, o: { list?: string; expires?: number; withdrawn?: number } = {}) {
  for (let i = 0; i < n; i++)
    await q(
      "INSERT INTO invites (email, created_at, created_by, expires_at, withdrawn_at, mail_state, list_state) VALUES (?1, ?2, ?3, ?4, ?5, 'queued', ?6)",
      `p${String(i).padStart(3, "0")}@example.org`,
      i,
      ADMIN,
      o.expires ?? Date.now() + 86_400_000,
      o.withdrawn ?? null,
      o.list ?? "off",
    ).run();
}
const rows = async () => (await q("SELECT * FROM invites ORDER BY email").all<Record<string, any>>()).results;
const states = async () => (await rows()).map((r) => r.mail_state);
/** lets every pause and window pass */
const later = async (ms: number) => {
  await q("UPDATE invites SET mail_next_at = mail_next_at - ?1, claimed_at = claimed_at - ?1, sent_at = sent_at - ?1", ms).run();
  await q("UPDATE mail_sends SET at = at - ?1", ms).run();
  await q("UPDATE mail_settings SET hold_until = hold_until - ?1", ms).run();
};

beforeEach(async () => {
  await q("DELETE FROM invites").run();
  await q("DELETE FROM mail_settings").run();
  await q("DELETE FROM mail_sends").run();
  fake();
  await save();
});
afterEach(() => setMailTransportForTests(null));

describe("the mail queue", () => {
  it("sends each mail once, ten to a connection", async () => {
    await invite(25);
    expect(await run()).toEqual({ waiting: 0, sent: 25, failed: 0, next_at: null, stopped: null });
    expect(server.connections).toBe(3);
    expect(await run()).toMatchObject({ sent: 0 });
    expect(new Set(server.mails.map((m) => m.to)).size).toBe(25);
    expect(server.mails).toHaveLength(25);
    expect((await rows())[0]).toMatchObject({ mail_state: "sent", mail_tries: 1, mail_error: null });
  });

  it("two runs at once send nothing twice", async () => {
    await invite(12);
    const [a, b] = await Promise.all([run(), run()]);
    expect(a.sent + b.sent).toBe(12);
    expect(server.mails).toHaveLength(12);
  });

  it("does nothing without settings or without rows", async () => {
    expect(await run()).toEqual({ waiting: 0, sent: 0, failed: 0, next_at: null, stopped: null });
    await q("DELETE FROM mail_settings").run();
    await invite(1);
    expect(await run()).toMatchObject({ waiting: 1, sent: 0 });
    expect(server.connections).toBe(0);
  });

  it.each([
    ["per_minute", 3, 60_000],
    ["per_hour", 4, 3_600_000],
    ["per_day", 5, 86_400_000],
  ])("holds the limit %s", async (field, n, ms) => {
    await save({ per_minute: 100, per_hour: 2000, per_day: 10_000, [field]: n });
    await invite(12);
    const t = Date.now();
    const first = await run();
    expect(first).toMatchObject({ sent: n, waiting: 12 - n });
    expect(first.next_at).toBeGreaterThanOrEqual(t + ms);
    expect(await run()).toMatchObject({ sent: 0 });
    await later(ms + 1);
    expect(await run()).toMatchObject({ sent: n });
    expect(server.mails).toHaveLength(2 * n);
  });

  it("a refusal for the moment: growing pauses, and an end after the last try", async () => {
    fake({ answer: (v) => (v === "RCPT" ? "451 later" : null) });
    await invite(1);
    for (let i = 0; i < MAX_TRIES - 1; i++) {
      const t = Date.now();
      const r = await run();
      const row = (await rows())[0]!;
      expect(row).toMatchObject({ mail_state: "queued", mail_tries: i + 1, mail_error: "recipient_refused:451" });
      expect(row.mail_next_at).toBeGreaterThanOrEqual(t + RETRY_PAUSES_MS[i]!);
      expect(r.next_at).toBe(row.mail_next_at);
      // not before its time
      expect(await run()).toMatchObject({ sent: 0 });
      expect(server.connections).toBe(i + 1);
      await later(RETRY_PAUSES_MS[i]!);
    }
    expect(await run()).toMatchObject({ failed: 1, waiting: 0, next_at: null });
    expect((await rows())[0]).toMatchObject({ mail_state: "failed", mail_tries: MAX_TRIES });
  });

  it("a refusal for good fails that one at once and the others go", async () => {
    fake({ answer: (v, l) => (v === "RCPT" && l.includes("p001@") ? "550 no such user" : null) });
    await invite(3);
    expect(await run()).toMatchObject({ sent: 2, failed: 1 });
    expect(await states()).toEqual(["sent", "failed", "sent"]);
  });

  it.each([
    ["cannot be reached", 465, { openError: "proxy request failed" }],
    ["offers no encryption", 587, { offerStartTls: false }],
    ["cannot check the password right now", 465, { answer: (v: string) => (v === "AUTH" ? "454 later" : null) }],
  ])("a server that %s holds the queue: one try per pause, and no mail loses one", async (_n, port, o) => {
    if (port !== 465) await save({ port });
    fake(o as FakeOptions);
    await invite(15);
    // hours of an outage
    for (let i = 0; i < 8; i++) {
      const t = Date.now();
      const r = await run();
      expect(r).toMatchObject({ sent: 0, failed: 0, waiting: 15, stopped: null });
      const pause = HOLD_PAUSES_MS[Math.min(i, HOLD_PAUSES_MS.length - 1)]!;
      expect(r.next_at).toBeGreaterThanOrEqual(t + pause);
      // not before the pause is over
      await run();
      expect(server.connections).toBe(i + 1);
      await later(pause);
    }
    expect((await rows()).every((r) => r.mail_state === "queued" && r.mail_tries === 0)).toBe(true);
    const seen = (await (await call("/app/api/admin/mail", { as: ADMIN }, e())).json()) as any;
    expect(seen.queue.stopped).toBeNull();
    expect(await q("SELECT COUNT(*) AS n FROM mail_sends").first()).toEqual({ n: 0 });
    fake();
    expect(await run()).toMatchObject({ sent: 15 });
    expect(await q("SELECT hold_until, holds FROM mail_settings").first()).toEqual({ hold_until: null, holds: 0 });
  });

  it("closed in the middle: the mails not yet begun lose no try", async () => {
    let n = 0;
    fake({ answer: (v) => (v === "MAIL" && ++n === 2 ? "421 bye" : null) });
    await invite(3);
    expect(await run()).toMatchObject({ sent: 1, waiting: 2 });
    expect((await rows()).map((r) => [r.mail_state, r.mail_tries])).toEqual([["sent", 1], ["queued", 1], ["queued", 0]]);
  });

  it.each([
    ["a wrong password", { password: "another" }, "login:535"],
    ["a refused sender", { answer: (v: string) => (v === "MAIL" ? "553 not yours" : null) }, "sender_refused:553"],
  ])("%s stops the whole queue until the settings are saved or a test works", async (_n, o, why) => {
    fake(o as FakeOptions);
    await invite(15);
    expect(await run()).toMatchObject({ sent: 0, waiting: 15, stopped: why, next_at: null });
    expect(await run()).toMatchObject({ stopped: why });
    expect(server.connections).toBe(1);
    expect((await rows()).every((r) => r.mail_state === "queued" && r.mail_tries === 0)).toBe(true);
    const seen = (await (await call("/app/api/admin/mail", { as: ADMIN }, e())).json()) as any;
    expect(seen.queue.stopped.error).toBe(why.split(":")[0]);
    fake();
    await call("/app/api/admin/mail/test", { method: "POST", as: ADMIN, json: {} }, e());
    expect(await run()).toMatchObject({ sent: 15, stopped: null });
  });

  it("an interrupted run: nothing for ten minutes, then once more", async () => {
    await invite(1);
    await q("UPDATE invites SET mail_state = 'sending', claimed_at = ?1, mail_tries = 1", Date.now()).run();
    expect(await run()).toMatchObject({ sent: 0, waiting: 1 });
    await later(STALE_MS);
    expect(await run()).toMatchObject({ sent: 1 });
    expect((await rows())[0]).toMatchObject({ mail_state: "sent", mail_tries: 2 });
  });

  it("interrupted on its last try: failed, not sent again", async () => {
    await invite(1);
    await q("UPDATE invites SET mail_state = 'sending', claimed_at = ?1, mail_tries = ?2", Date.now() - STALE_MS - 1, MAX_TRIES).run();
    expect(await run()).toMatchObject({ sent: 0, waiting: 0 });
    expect((await rows())[0]).toMatchObject({ mail_state: "failed", mail_error: "interrupted" });
    expect(server.connections).toBe(0);
  });

  it("another runner's lease is respected, an old one is not", async () => {
    await invite(1);
    await q("UPDATE mail_settings SET lease_until = ?1", Date.now() + 60_000).run();
    expect(await run()).toMatchObject({ sent: 0, waiting: 1 });
    await q("UPDATE mail_settings SET lease_until = ?1", Date.now() - 1).run();
    expect(await run()).toMatchObject({ sent: 1 });
    expect(await q("SELECT lease_until FROM mail_settings").first()).toEqual({ lease_until: null });
  });

  it("sends nothing to the withdrawn or expired", async () => {
    await invite(1, { withdrawn: 1 });
    await q("INSERT INTO invites (email, created_at, created_by, expires_at, mail_state, list_state) VALUES ('old@example.org', 0, ?1, 1, 'queued', 'off')", ADMIN).run();
    expect(await run()).toMatchObject({ sent: 0, waiting: 0 });
    expect(await states()).toEqual(["none", "none"]);
    expect(server.connections).toBe(0);
  });

  it("waits for the login list when asked to", async () => {
    await invite(1, { list: "pending" });
    expect(await run({ waitForList: true })).toMatchObject({ sent: 0, waiting: 1 });
    expect(await run()).toMatchObject({ sent: 1 });
  });
});
