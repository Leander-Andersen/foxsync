// Invitations (DESIGN section 100), against a made-up Cloudflare and a made-up mail server. Nothing leaves this process.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { LIST_MAX, setListFetchForTests } from "../../src/accessList";
import { VALID_MS } from "../../src/invites";
import { setSenderForTests, MAX_TRIES, STALE_MS } from "../../src/inviteQueue";
import { JOBS_CRON, runJobs } from "../../src/jobs";
import { ulid } from "../../src/util";
import { ADMIN, baseEnv, call, ensureAccount, enrollDevice, freshEmail, jsonOf, type TestEnv } from "./helpers";

const TOKEN = "cf-token-that-must-never-show-up-0123456789";
const ACCOUNT = "a".repeat(32);
const LIST = "11111111-2222-3333-4444-555555555555";
const A = "/app/api/admin";

const db = () => baseEnv().DB;
const q = (sql: string, ...b: unknown[]) => db().prepare(sql).bind(...b);
const all = async <T = any>(sql: string, ...b: unknown[]) => (await q(sql, ...b).all<T>()).results;
const one = async <T = any>(sql: string, ...b: unknown[]) => (await q(sql, ...b).first<T>())!;

// ---- the made-up Cloudflare ----
const cf = {
  items: [] as string[],
  calls: [] as { method: string; path: string; body: any }[],
  status: 200,
  /** items per page of the answer */
  perPage: 1000,
};
const fakeFetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
  const url = new URL(String(input));
  expect(url.origin).toBe("https://api.cloudflare.com");
  expect(url.pathname.startsWith(`/client/v4/accounts/${ACCOUNT}/gateway/lists/${LIST}`)).toBe(true);
  expect(new Headers(init?.headers).get("authorization")).toBe("Bearer " + TOKEN);
  expect(init?.redirect).toBe("manual");
  const body = init?.body ? JSON.parse(String(init.body)) : null;
  cf.calls.push({ method: init?.method ?? "GET", path: url.pathname, body });
  // a real error answer may quote the request: none of it may reach anybody
  if (cf.status !== 200) return Response.json({ success: false, errors: [{ code: 1000, message: "bad token " + TOKEN }] }, { status: cf.status });
  if (init?.method === "PATCH") {
    for (const r of body.remove ?? []) cf.items = cf.items.filter((i) => i !== r);
    for (const a of body.append ?? []) {
      if (cf.items.includes(a.value) || cf.items.length >= LIST_MAX) return Response.json({ success: false, errors: [] }, { status: 400 });
      expect(a.description).toBeUndefined();
      cf.items.push(a.value);
    }
    return Response.json({ success: true, result: {} });
  }
  const page = Number(url.searchParams.get("page") ?? "1");
  const pages = Math.max(Math.ceil(cf.items.length / cf.perPage), 1);
  return Response.json({ success: true, result: cf.items.slice((page - 1) * cf.perPage, page * cf.perPage).map((value) => ({ value })), result_info: { total_pages: pages } });
}) as typeof fetch;

// ---- the made-up mail server ----
const mail = {
  sent: [] as { to: string; subject: string; text: string }[],
  calls: 0,
  answer: null as null | ((to: string) => { ok: boolean; error?: string; code?: number }),
};

const env = (vars: Record<string, string | undefined> = {}): TestEnv => {
  const all: Record<string, string | undefined> = { SETTINGS_KEY: btoa("k".repeat(32)), ...vars };
  return new Proxy(baseEnv(), { get: (t, k) => (k in all ? all[k as string] : Reflect.get(t, k)) });
};
const withList = () => env({ CF_LIST_TOKEN: TOKEN, CF_ACCOUNT_ID: ACCOUNT, CF_LIST_ID: LIST });

async function mailSetUp(per_minute = 1000, per_day = 100_000) {
  await q(
    `INSERT OR REPLACE INTO mail_settings (id, host, port, username, password_box, from_name, from_address, per_minute, per_day, updated_at)
     VALUES (1, 'smtp.example.org', 465, 'u', 'box', 'foxsync', 'foxsync@example.org', ?1, ?2, ?3)`,
    per_minute,
    per_day,
    Date.now() - 1000,
  ).run();
}

type Person = { email: string; alias?: string; name?: string };
async function invite(people: Person[], e: TestEnv = env(), send_mail = true): Promise<{ email: string; result: string }[]> {
  const r = await call(`${A}/invites`, { method: "POST", as: ADMIN, json: { people, send_mail } }, e);
  expect(r.status).toBe(200);
  return (await jsonOf(r)).results;
}
const run = async (e: TestEnv = env()) => jsonOf(await call(`${A}/invites/run`, { method: "POST", as: ADMIN, json: {} }, e));
const list = async (query = "?limit=200", e: TestEnv = env()) => jsonOf(await call(`${A}/invites${query}`, { as: ADMIN }, e));
const session = async (email: string, e: TestEnv = env()) => jsonOf(await call("/app/api/session", { as: email }, e));
const stateOf = async (email: string) => (await list(`?limit=1&q=${encodeURIComponent(email)}`)).invites[0]?.state;
const accountsOf = async (email: string) => all("SELECT account_id FROM identities WHERE email = ?1", email);

beforeEach(async () => {
  cf.items = [];
  cf.calls = [];
  cf.status = 200;
  cf.perPage = 1000;
  mail.sent = [];
  mail.calls = 0;
  mail.answer = null;
  setListFetchForTests(fakeFetch);
  setSenderForTests(async (_e, mails) => {
    mail.calls++;
    return mails.map((m) => {
      const a = mail.answer?.(m.to) ?? { ok: true };
      if (a.ok) mail.sent.push(m);
      return { to: m.to, ...a };
    });
  });
  await db().batch([
    q("DELETE FROM invites"),
    q("DELETE FROM access_list_removals"),
    q("DELETE FROM mail_settings"),
    q("UPDATE invite_state SET origin = NULL, mail_lease = NULL, mail_stop = NULL, mail_stop_at = NULL, list_lease = NULL, list_error = NULL, list_next_at = NULL, list_used = NULL, list_missing = NULL, list_checked_at = NULL"),
  ]);
});
afterEach(() => {
  setListFetchForTests(null);
  setSenderForTests(null);
  vi.useRealTimers();
});

describe("who may", () => {
  it("refuses everybody but administrators, on every route", async () => {
    const user = freshEmail();
    await ensureAccount(user);
    for (const [method, path] of [
      ["GET", "/invites"],
      ["POST", "/invites"],
      ["POST", "/invites/check"],
      ["POST", "/invites/run"],
      ["POST", "/invites/retry"],
      ["POST", "/invites/a%40example.org/resend"],
      ["DELETE", "/invites/a%40example.org"],
      ["GET", "/access-list/check"],
      ["POST", "/access-list/add"],
      ["POST", "/access-list/remove"],
    ] as const) {
      for (const who of [user, freshEmail()]) {
        const r = await call(A + path, { method, as: who, ...(method === "GET" ? {} : { json: { people: [{ email: "x@example.org" }], send_mail: true, emails: ["x@example.org"] } }) }, withList());
        expect(r.status, `${method} ${path}`).toBe(403);
      }
    }
    expect((await all("SELECT 1 FROM invites")).length).toBe(0);
    expect(cf.calls.length).toBe(0);
  });

  it("lets an administrator's computer list and invite, and no other computer", async () => {
    const dev = await enrollDevice("admin-pc", ADMIN);
    const other = await enrollDevice("user-pc", freshEmail());
    const to = freshEmail("cli");
    for (const [token, want] of [[other.access, 403], [dev.access, 200]] as const) {
      const r = await call("/api/admin/invites", { method: "POST", token, json: { people: [{ email: to }], send_mail: false } }, env());
      expect(r.status).toBe(want);
      expect((await call("/api/admin/invites?limit=5", { token }, env())).status).toBe(want);
    }
    expect((await one("SELECT created_by FROM invites WHERE email = ?1", to)).created_by).toBe("device:" + ADMIN);
  });

  it("refuses hostile input", async () => {
    for (const body of [{}, { people: [], send_mail: true }, { people: "x", send_mail: true }, { people: [{ email: "a@example.org" }] }, { people: Array(101).fill({ email: "a@example.org" }), send_mail: false }]) {
      expect((await call(`${A}/invites`, { method: "POST", as: ADMIN, json: body }, env())).status).toBe(400);
    }
    const results = await invite(
      [null as any, { email: "<b>@x" }, { email: "a@example.org\r\nBcc: b@example.org" }, { email: 5 as any }, { email: "ok-hostile@example.org", alias: "not an address" }, { email: "named@example.org", name: "  \u0000Kari\r\n<img src=x onerror=1>\u202e " + "x".repeat(200) }],
      env(),
      false,
    );
    expect(results.map((r) => r.result)).toEqual(["invalid", "invalid", "invalid", "invalid", "invalid", "added"]);
    const name = (await one("SELECT name FROM invites WHERE email = 'named@example.org'")).name as string;
    expect(name.startsWith("Kari <img src=x onerror=1>")).toBe(true);
    expect([...name].length).toBeLessThanOrEqual(64);
    expect(name).not.toMatch(/[\u0000-\u001f\u202e]/);
    expect((await call(`${A}/invites/check`, { method: "POST", as: ADMIN, json: { emails: Array(501).fill("a@example.org") } })).status).toBe(400);
    expect((await call(`${A}/invites?state=bogus&limit=5`, { as: ADMIN })).status).toBe(400);
    expect((await call(`${A}/invites/nobody%40example.org`, { method: "DELETE", as: ADMIN, json: {} })).status).toBe(404);
  });
});

describe("first sign-in", () => {
  it("makes one account, without approval, and no administrator", async () => {
    const to = freshEmail("in");
    await invite([{ email: to, name: "Kari Example" }]);
    const s = await session(to);
    expect(s.account.name).toBe("Kari Example");
    expect(s.account.has_key).toBe(false);
    expect(s.is_admin).toBe(false);
    expect((await session(to)).account.id).toBe(s.account.id);
    expect((await accountsOf(to)).length).toBe(1);
    expect((await all("SELECT 1 FROM admins WHERE email = ?1", to)).length).toBe(0);
    expect(await stateOf(to)).toBe("used");
    const audit = await all("SELECT actor_email, target FROM audit_log WHERE action = 'invite.accept' AND target = ?1", to);
    expect(audit).toEqual([{ actor_email: to, target: to }]);
  });

  it("makes one account when two sign in at the same moment", async () => {
    const to = freshEmail("two");
    await invite([{ email: to }]);
    const before = (await one("SELECT COUNT(*) AS n FROM accounts")).n;
    const got = await Promise.all([session(to), session(to), session(to), session(to)]);
    expect(new Set(got.map((s) => s.account.id)).size).toBe(1);
    expect((await one("SELECT COUNT(*) AS n FROM accounts")).n).toBe(before + 1);
  });

  it("does nothing for a withdrawn, expired or used invitation, or another address", async () => {
    const [gone, late, spent] = [freshEmail("w"), freshEmail("e"), freshEmail("s")];
    await invite([{ email: gone }, { email: late }, { email: spent }]);
    expect((await call(`${A}/invites/${encodeURIComponent(gone)}`, { method: "DELETE", as: ADMIN, json: {} }, env())).status).toBe(200);
    await q("UPDATE invites SET expires_at = ?2 WHERE email = ?1", late, Date.now() - 1).run();
    const id = (await session(spent)).account.id;
    // the account loses the address: the used invitation does not give another
    await q("DELETE FROM identities WHERE account_id = ?1", id).run();
    for (const who of [gone, late, spent, freshEmail("stranger")]) {
      const s = await session(who);
      expect(s.account, who).toBeNull();
      expect((await accountsOf(who)).length).toBe(0);
    }
    expect(await stateOf(gone)).toBe("withdrawn");
    expect(await stateOf(late)).toBe("expired");
    expect((await call(`${A}/invites/${encodeURIComponent(spent)}`, { method: "DELETE", as: ADMIN, json: {} }, env())).status).toBe(409);
    // inviting again is a new invitation
    expect((await invite([{ email: gone }, { email: late }, { email: spent }])).map((r) => r.result)).toEqual(["added", "added", "added"]);
    expect((await session(spent)).account).not.toBeNull();
  });

  it("takes either of two addresses, once, and gives the account both", async () => {
    const [mailAddr, login] = [freshEmail("mail"), freshEmail("login")];
    await invite([{ email: mailAddr, alias: login }]);
    const s = await session(login);
    expect((await session(mailAddr)).account.id).toBe(s.account.id);
    expect((await accountsOf(login)).length + (await accountsOf(mailAddr)).length).toBe(2);
  });

  it("is used up when the address got an account another way", async () => {
    const to = freshEmail("other-way");
    await invite([{ email: to }]);
    const id = (await ensureAccountBySql(to));
    await run();
    await q("DELETE FROM identities WHERE account_id = ?1", id).run();
    expect((await session(to)).account).toBeNull();
  });

  it("never puts an administrator's address next to another one", async () => {
    const x = freshEmail("x");
    expect((await invite([{ email: x, alias: ADMIN }]))[0]!.result).toBe("invalid");
    expect((await invite([{ email: "boot2@example.org", alias: x }]))[0]!.result).toBe("invalid");
    // made administrator after the invitation
    const [a, b] = [freshEmail("a"), freshEmail("b")];
    await invite([{ email: a, alias: b }]);
    await q("INSERT INTO admins (email, added_by, added_at) VALUES (?1, 'x', 1)", b).run();
    const s = await session(a);
    expect(s.is_admin).toBe(false);
    expect((await accountsOf(b)).length).toBe(0);
    await q("DELETE FROM admins WHERE email = ?1", b).run();
  });
});

async function ensureAccountBySql(email: string): Promise<string> {
  const id = ulid();
  await db().batch([
    q("INSERT INTO accounts (id, name, created_at) VALUES (?1, ?2, 1)", id, email),
    q("INSERT INTO identities (email, sub, account_id, created_at) VALUES (?1, NULL, ?2, 1)", email, id),
  ]);
  return id;
}

describe("inviting", () => {
  it("answers per person, and a repeated call changes nothing", async () => {
    await mailSetUp();
    const [fresh, has, asked, denied] = [freshEmail("n"), freshEmail("h"), freshEmail("p"), freshEmail("d")];
    await ensureAccount(has);
    for (const who of [asked, denied]) await call("/app/api/signup", { method: "POST", as: who });
    await call(`${A}/signups/${encodeURIComponent(denied)}/deny`, { method: "POST", as: ADMIN, json: {} });

    const emails = [fresh, has, asked, denied, "nonsense"];
    const check = await jsonOf(await call(`${A}/invites/check`, { method: "POST", as: ADMIN, json: { emails } }));
    expect(check).toEqual({ [fresh]: "new", [has]: "account", [asked]: "signup_pending", [denied]: "signup_denied", nonsense: "invalid" });
    expect((await all("SELECT 1 FROM invites")).length).toBe(0);

    const people = emails.slice(0, 4).map((email) => ({ email, name: "N " + email }));
    expect((await invite(people)).map((r) => r.result)).toEqual(["added", "has_account", "approved", "added"]);
    // the waiting request is approved at once, as approving does
    expect((await one("SELECT status FROM signup_requests WHERE email = ?1", asked)).status).toBe("approved");
    expect((await accountsOf(asked)).length).toBe(1);
    expect((await all("SELECT 1 FROM audit_log WHERE action = 'signup.approve' AND target = ?1", asked)).length).toBe(1);
    expect(await stateOf(asked)).toBe("used");
    expect(await stateOf(fresh)).toBe("waiting");

    const rows = await all("SELECT * FROM invites ORDER BY email");
    const lines = (await one("SELECT COUNT(*) AS n FROM audit_log WHERE action = 'invite.create'")).n;
    expect((await invite(people)).map((r) => r.result)).toEqual(["exists", "has_account", "has_account", "exists"]);
    expect(await all("SELECT * FROM invites ORDER BY email")).toEqual(rows);
    expect((await one("SELECT COUNT(*) AS n FROM audit_log WHERE action = 'invite.create'")).n).toBe(lines);
    expect((await invite([{ email: fresh.toUpperCase() }, { email: "twice@example.org" }, { email: "TWICE@example.org" }])).map((r) => r.result)).toEqual(["exists", "added", "exists"]);
  });

  it("takes 100 at once and pages the list, with search and states", async () => {
    const people = Array.from({ length: 100 }, (_, i) => ({ email: `bulk${i}@example.org`, name: i === 7 ? "Åse Ødegård" : `Bulk ${i}` }));
    expect((await invite(people, env(), false)).filter((r) => r.result === "added").length).toBe(100);
    const first = await list("?limit=30");
    expect(first.total).toBe(100);
    const seen = new Set(first.invites.map((i: any) => i.email));
    let cursor = first.next_cursor;
    while (cursor) {
      const p = await list("?limit=30&cursor=" + cursor);
      for (const i of p.invites) seen.add(i.email);
      cursor = p.next_cursor;
    }
    expect(seen.size).toBe(100);
    expect((await list("?limit=5&q=" + encodeURIComponent("ødegård åse"))).total).toBe(1);
    expect((await list("?limit=5&state=no_mail")).total).toBe(100);
    expect((await list("?limit=5&state=sent")).total).toBe(0);
  });
});

describe("mail", () => {
  it("sends in slices, says nothing secret, and only once", async () => {
    await mailSetUp();
    await invite(Array.from({ length: 25 }, (_, i) => ({ email: `s${i}@example.org` })));
    const r1 = await run();
    expect([r1.sent, r1.waiting]).toEqual([10, 15]);
    await run();
    const r3 = await run();
    expect([r3.sent, r3.waiting, r3.next_at]).toEqual([5, 0, null]);
    await run();
    expect(new Set(mail.sent.map((m) => m.to)).size).toBe(25);
    expect(mail.sent.length).toBe(25);
    const m = mail.sent.find((x) => x.to === "s3@example.org")!;
    expect(m.text).toContain(ADMIN);
    expect(m.text).toContain("http://localhost/app/");
    expect(m.text).toContain("s3@example.org");
    expect(m.text).not.toMatch(/[?&](token|code|key|invite)=/i);
    expect((await list()).invites.every((i: any) => i.state === "sent")).toBe(true);
  });

  it("creates invitations without mail when mail is not set up", async () => {
    await invite([{ email: "nomail@example.org" }]);
    expect(await stateOf("nomail@example.org")).toBe("no_mail");
    expect((await list()).mail_ready).toBe(false);
    await run();
    expect(mail.calls).toBe(0);
  });

  it("stops the queue at a refused sign-in, until the settings are saved or a person asks", async () => {
    await mailSetUp();
    await invite(Array.from({ length: 30 }, (_, i) => ({ email: `l${i}@example.org` })));
    mail.answer = () => ({ ok: false, error: "login", code: 535 });
    const r = await run();
    expect([r.stopped, r.waiting, r.failed, r.next_at]).toEqual(["login:535", 30, 0, null]);
    await run();
    await runJobs(env());
    expect(mail.calls).toBe(1);
    expect((await all("SELECT 1 FROM invites WHERE mail_tries <> 0")).length).toBe(0);
    expect((await list()).mail_stopped).toBe("login:535");
    // "try again": one attempt, and it stops again
    await call(`${A}/invites/retry`, { method: "POST", as: ADMIN, json: {} }, env());
    await run();
    expect(mail.calls).toBe(2);
    await run();
    expect(mail.calls).toBe(2);
    // the settings were saved
    await new Promise((r) => setTimeout(r, 5));
    await q("UPDATE mail_settings SET updated_at = ?1", Date.now()).run();
    mail.answer = null;
    expect((await run()).sent).toBe(10);
  });

  it("gives up on a refused address at once, and tries a busy server again later, four times", async () => {
    await mailSetUp();
    await invite([{ email: "no-such@example.org" }, { email: "busy@example.org" }, { email: "fine@example.org" }]);
    mail.answer = (to) => (to === "no-such@example.org" ? { ok: false, error: "recipient_refused", code: 550 } : to === "busy@example.org" ? { ok: false, error: "recipient_refused", code: 450 } : { ok: true });
    const r = await run();
    expect([r.sent, r.failed, r.waiting]).toEqual([1, 1, 1]);
    expect(r.next_at).toBeGreaterThan(Date.now() + 9 * 60_000);
    expect((await list("?limit=5&state=failed")).invites[0].mail_error).toBe("recipient_refused:550");
    for (let i = 1; i < MAX_TRIES; i++) {
      await q("UPDATE invites SET mail_next_at = 1 WHERE email = 'busy@example.org'").run();
      await run();
    }
    expect(await stateOf("busy@example.org")).toBe("failed");
    expect(mail.calls).toBe(MAX_TRIES);
  });

  it("keeps within the limits a minute and a day", async () => {
    await mailSetUp(7, 12);
    await invite(Array.from({ length: 30 }, (_, i) => ({ email: `m${i}@example.org` })));
    const r = await run();
    expect(r.sent).toBe(7);
    const held = await run();
    expect(held.sent).toBe(0);
    expect(held.next_at).toBeGreaterThan(Date.now() + 50_000);
    await q("UPDATE invites SET sent_at = sent_at - 120000, claimed_at = claimed_at - 120000 WHERE sent_at IS NOT NULL").run();
    expect((await run()).sent).toBe(5); // 12 a day
    await q("UPDATE invites SET sent_at = sent_at - 120000, claimed_at = claimed_at - 120000 WHERE sent_at IS NOT NULL").run();
    const last = await run();
    expect(last.sent).toBe(0);
    expect(last.next_at).toBeGreaterThan(Date.now() + 3_600_000);
  });

  it("sends a slice again that was claimed and never written down", async () => {
    await mailSetUp();
    await invite([{ email: "cut@example.org" }]);
    await q("UPDATE invites SET mail_state = 'sending', mail_tries = 1, claimed_at = ?1", Date.now()).run();
    expect((await run()).sent).toBe(0);
    await q("UPDATE invites SET claimed_at = ?1", Date.now() - STALE_MS - 1).run();
    expect((await run()).sent).toBe(1);
  });

  it("does not send twice when the page and the job run together", async () => {
    await mailSetUp();
    await invite(Array.from({ length: 40 }, (_, i) => ({ email: `c${i}@example.org` })));
    await Promise.all([run(), run(), runJobs(env()), run(), runJobs(env())]);
    await runJobs(env());
    expect(mail.sent.length).toBe(40);
    expect(new Set(mail.sent.map((m) => m.to)).size).toBe(40);
  });

  it("sends again at most once an hour, and renews the 30 days", async () => {
    await mailSetUp();
    const to = "again@example.org";
    await invite([{ email: to }]);
    await run();
    const resend = () => call(`${A}/invites/${encodeURIComponent(to)}/resend`, { method: "POST", as: ADMIN, json: {} }, env());
    expect((await resend()).status).toBe(429);
    await q("UPDATE invites SET sent_at = ?1, claimed_at = NULL, expires_at = ?1", Date.now() - 3_700_000).run();
    expect(await stateOf(to)).toBe("expired");
    expect((await resend()).status).toBe(200);
    expect((await one("SELECT expires_at FROM invites")).expires_at).toBeGreaterThan(Date.now() + VALID_MS - 60_000);
    expect((await run()).sent).toBe(1);
  });
});

describe("login list", () => {
  it("adds before the mail goes out, 50 a call, and remembers what it added", async () => {
    await mailSetUp();
    cf.items = ["byhand@example.org"];
    const people = [{ email: "byhand@example.org" }, ...Array.from({ length: 30 }, (_, i) => ({ email: `p${i}@example.org`, alias: `q${i}@example.org` }))];
    await invite(people, withList());
    expect((await list("?limit=1", withList())).list.pending).toBe(31);
    const r = await run(withList());
    // one slice of the list is 25 invitations; mail goes only to those already on it
    expect(r.list.pending).toBe(6);
    expect(mail.sent.length).toBe(10);
    for (const m of mail.sent) expect(cf.items).toContain(m.to);
    await run(withList());
    expect(cf.items.length).toBe(61);
    for (const c of cf.calls) expect((c.body?.append ?? []).length).toBeLessThanOrEqual(50);
    expect((await one("SELECT list_added_by_us AS a FROM invites WHERE email = 'byhand@example.org'")).a).toBe(0);
    expect((await one("SELECT COUNT(*) AS n FROM invites WHERE list_added_by_us = 1 AND alias_added_by_us = 1")).n).toBe(30);
  });

  it("takes off only what it added, when withdrawn or expired, and nothing that is still needed", async () => {
    const [mine, late] = ["mine@example.org", "late@example.org"];
    cf.items = ["byhand@example.org", "stranger@example.org"];
    await invite([{ email: "byhand@example.org" }, { email: mine }, { email: late }], withList());
    await run(withList());
    await q("UPDATE invites SET expires_at = 1 WHERE email = ?1", late).run();
    for (const who of ["byhand@example.org", mine]) await call(`${A}/invites/${encodeURIComponent(who)}`, { method: "DELETE", as: ADMIN, json: {} }, withList());
    await run(withList());
    expect(cf.items.sort()).toEqual(["byhand@example.org", "stranger@example.org"]);
    expect((await all("SELECT 1 FROM access_list_removals")).length).toBe(0);
    // queued by somebody else (deleting an account): an administrator and a person with an account stay
    const has = freshEmail("has");
    await ensureAccount(has);
    cf.items = [ADMIN, has, "left@example.org"];
    for (const e of cf.items) await q("INSERT INTO access_list_removals (email, requested_at) VALUES (?1, 1)", e).run();
    await run(withList());
    expect(cf.items.sort()).toEqual([ADMIN, has].sort());
  });

  it("says when the list is full, adds what fits and holds the mail of the rest", async () => {
    await mailSetUp();
    cf.items = Array.from({ length: LIST_MAX - 2 }, (_, i) => `full${i}@example.org`);
    await invite(Array.from({ length: 5 }, (_, i) => ({ email: `f${i}@example.org` })), withList());
    const r = await run(withList());
    expect(r.list.error).toBe("list_full");
    expect(r.list.pending).toBe(3);
    expect(mail.sent.length).toBe(2);
    expect(cf.items.length).toBe(LIST_MAX);
  });

  it("reads a list in several pages", async () => {
    cf.perPage = 2;
    cf.items = ["a@example.org", "b@example.org", "c@example.org", "d@example.org", "e@example.org"];
    const c = await jsonOf(await call(`${A}/access-list/check`, { as: ADMIN }, withList()));
    expect(c.used).toBe(5);
    expect(c.extra.length).toBe(5);
  });

  it("works without a token: who to add by hand", async () => {
    const has = freshEmail("hand");
    await ensureAccount(has);
    await invite([{ email: "byhand2@example.org" }]);
    const c = await jsonOf(await call(`${A}/access-list/check`, { as: ADMIN }, env()));
    expect(c.configured).toBe(false);
    for (const e of [has, "byhand2@example.org", ADMIN]) expect(c.missing).toContain(e);
    expect((await call(`${A}/access-list/add`, { method: "POST", as: ADMIN, json: { emails: [has] } }, env())).status).toBe(409);
    expect(cf.calls.length).toBe(0);
    expect((await list()).list.configured).toBe(false);
  });

  it("checks, adds the missing and removes chosen extras, never an administrator or somebody with an account", async () => {
    const has = freshEmail("acc");
    await ensureAccount(has);
    await q("INSERT OR IGNORE INTO admins (email, added_by, added_at) VALUES ('second@example.org', 'x', 1)").run();
    cf.items = ["Extra@Example.org", "gone@example.org", "second@example.org", ADMIN];
    const check = () => call(`${A}/access-list/check`, { as: ADMIN }, withList()).then(jsonOf);
    const c = await check();
    expect(c.missing).toContain(has);
    expect(c.extra.map((x: any) => x.email)).toEqual(["extra@example.org", "gone@example.org"]);
    const post = (path: string, emails: unknown) => call(`${A}/access-list/${path}`, { method: "POST", as: ADMIN, json: { emails } }, withList());
    for (const who of [ADMIN, "second@example.org", "BOOT2@example.org", has]) {
      expect((await post("remove", ["gone@example.org", who])).status, who).toBe(409);
    }
    expect(cf.items.length).toBe(4);
    expect((await jsonOf(await post("add", [has, "nobody-knows@example.org"]))).added).toBe(1);
    expect(cf.items).not.toContain("nobody-knows@example.org");
    expect((await jsonOf(await post("remove", ["extra@example.org"]))).removed).toBe(1);
    expect(cf.items).toEqual(["gone@example.org", "second@example.org", ADMIN, has]);
    expect((await all("SELECT 1 FROM audit_log WHERE action IN ('access_list.add', 'access_list.remove')")).length).toBe(2);
    for (const bad of [[], "x", [1], Array(101).fill("a@example.org")]) expect((await post("remove", bad)).status).toBe(400);
    await q("DELETE FROM admins WHERE email = 'second@example.org'").run();
  });

  it("never shows the token, whatever Cloudflare answers", async () => {
    await mailSetUp();
    const logged: string[] = [];
    const spies = (["log", "warn", "error", "info"] as const).map((k) => vi.spyOn(console, k).mockImplementation((...a) => void logged.push(a.map(String).join(" "))));
    const answers: string[] = [];
    const see = async (r: Response) => {
      const t = await r.text();
      answers.push(t);
      return t;
    };
    await invite([{ email: "tok@example.org" }], withList());
    for (const [status, code] of [[403, "token_refused"], [404, "list_not_found"], [429, "rate_limited"], [500, "unreachable"], [400, "refused"], [302, "unreachable"]] as const) {
      cf.status = status;
      await q("UPDATE invite_state SET list_next_at = NULL").run();
      const r = JSON.parse(await see(await call(`${A}/invites/run`, { method: "POST", as: ADMIN, json: {} }, withList())));
      expect(r.list.error).toBe(code);
      await see(await call(`${A}/access-list/check`, { as: ADMIN }, withList()));
      await see(await call(`${A}/invites?limit=5`, { as: ADMIN }, withList()));
    }
    // held: no mail to an address that is not on the list, and Cloudflare is left alone for a while
    expect(mail.calls).toBe(0);
    const calls = cf.calls.length;
    await run(withList());
    expect(cf.calls.length).toBe(calls);
    setListFetchForTests((async () => {
      throw new Error("network " + TOKEN);
    }) as typeof fetch);
    await see(await call(`${A}/access-list/check`, { as: ADMIN }, withList()));
    await runJobs(withList());
    const stored = JSON.stringify([await all("SELECT * FROM invite_state"), await all("SELECT * FROM audit_log")]);
    for (const s of spies) s.mockRestore();
    for (const text of [...answers, ...logged, stored]) expect(text).not.toContain(TOKEN);
  });

  it("is done for 300 people by the job alone, and again changes nothing", async () => {
    await mailSetUp();
    for (let i = 0; i < 3; i++) await invite(Array.from({ length: 100 }, (_, k) => ({ email: `big${i}-${k}@example.org` })), withList());
    await runJobs(withList());
    expect(cf.items.length).toBe(300);
    expect(mail.sent.length).toBe(300);
    const calls = [cf.calls.length, mail.calls];
    await runJobs(withList());
    await runJobs(withList());
    // the nightly comparison was made by the first run; nothing else is asked
    expect([cf.calls.length, mail.calls]).toEqual(calls);
    expect((await one("SELECT list_missing AS m FROM invite_state")).m).toBeGreaterThanOrEqual(1); // the administrator
  });

  it("ignores ids that are not ids", async () => {
    const e = env({ CF_LIST_TOKEN: TOKEN, CF_ACCOUNT_ID: "../../x", CF_LIST_ID: LIST });
    expect((await list("?limit=1", e)).list.configured).toBe(false);
    expect((await call(`${A}/access-list/check`, { as: ADMIN }, e).then(jsonOf)).configured).toBe(false);
  });
});

it("has the job in the ten-minute cron", async () => {
  const { JOBS } = await import("../../src/jobs");
  expect(JOBS.map((j) => j.name)).toContain("invites");
  expect(JOBS_CRON).toBeTruthy();
});
