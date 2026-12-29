// Every administrator write looks in its own batch whether the one asking is still an administrator (DESIGN section 95).
//
// The routes are read from the source, so a new one fails here until it is in CASES (or in EXEMPT, with a reason). Each
// case is called twice: as it is, which must work, so the request is a real one; and with the rights taken away just
// before the route's first write, which must answer 403 and change nothing.
import { env } from "cloudflare:workers";
import { afterEach, beforeAll, beforeEach, describe, expect, it } from "vitest";
import { setListFetchForTests } from "../../src/accessList";
import { setReleasePubkeyForTests } from "../../src/agent";
import { diagDB } from "../../src/diag/store";
import { setMailTransportForTests } from "../../src/mail";
import { resetTargetCache } from "../../src/target";
import { FakeSmtp } from "../lib/fakesmtp";
import { ADMIN, PUBKEY, baseEnv, call, enrollDevice, ensureAccount, freshEmail, jsonOf, newProfile, signedRelease, type Dev, type TestEnv } from "./helpers";
import { ACCOUNT, LIST, TOKEN, cf, fakeFetch } from "./invitekit";

declare global {
  interface ImportMeta {
    glob(pattern: string, o: { query: string; import: string; eager: true }): Record<string, unknown>;
  }
}
const sources = import.meta.glob(["../../src/index.ts", "../../src/routes/*.ts"] as unknown as string, { query: "?raw", import: "default", eager: true }) as Record<string, string>;

const A = "/app/api/admin";

/** Administrator routes that are not GET: from a computer (`/api/admin/...`, scope device) and from the website. */
function adminWrites(): string[] {
  const out: string[] = [];
  for (const [file, src] of Object.entries(sources)) {
    const calls = src.match(/(?<![.\w])add\((?!method)/g)?.length ?? 0;
    const read = [...src.matchAll(/(?<![.\w])add\(\s*"(GET|POST|PUT|PATCH|DELETE)",\s*(?:`\$\{A\}([^`]*)`|"([^"]*)"),\s*"(public|device|session|user|admin)"/g)];
    // a route this cannot read would be a route nobody looks at
    expect({ file, read: read.length }).toEqual({ file, read: calls });
    for (const [, method, sub, whole, scope] of read) {
      const path = sub !== undefined ? A + sub : whole!;
      if (method !== "GET" && (scope === "admin" || path.startsWith(A) || path.startsWith("/api/admin"))) out.push(`${method} ${path}`);
    }
  }
  return out.sort();
}

/** No check of their own, and why. */
const EXEMPT: Record<string, string> = {
  [`POST ${A}/retention/preview`]: "writes nothing",
  [`POST ${A}/invites/check`]: "writes nothing",
  [`POST ${A}/access-list/discover`]: "writes nothing",
  [`POST ${A}/invites/run`]: "only moves on the invitations, list changes and mails already asked for; the cron does the same",
  [`POST ${A}/deletions/:id/run`]: "only moves on a deletion that was asked for with the check; the cron does the same",
  [`POST ${A}/backup/preview`]: "writes nothing",
  [`POST /api/admin/backup/preview`]: "writes nothing",
};

// ---- the world a case needs ----

const KEY = btoa("k".repeat(32));
const q = (sql: string, ...v: unknown[]) => env.DB.prepare(sql).bind(...v);
const VARS: Record<string, string> = { SETTINGS_KEY: KEY, CF_LIST_TOKEN: TOKEN, CF_ACCOUNT_ID: ACCOUNT, CF_LIST_ID: LIST };
const E = (): TestEnv => new Proxy(baseEnv(), { get: (t, p) => (typeof p === "string" && p in VARS ? VARS[p] : Reflect.get(t, p)) });

let seq = 0;
const person = async () => {
  const email = freshEmail("w");
  return { email, id: await ensureAccount(email) };
};

const h = (name: string) =>
  Array.from({ length: 8 }, (_, word) => {
    let x = 2166136261 ^ word;
    for (let i = 0; i < name.length; i++) x = Math.imul(x ^ name.charCodeAt(i), 16777619) >>> 0;
    return x.toString(16).padStart(8, "0");
  }).join("");
/** A computer's hardware of its own. */
const hardware = () => {
  const tag = "hw" + ++seq;
  return (["nic", "nic", "disk"] as const).map((kind, part) => ({ kind, part, hash: h(tag + part) }));
};
async function asking(parts: ReturnType<typeof hardware>): Promise<{ device_code: string; user_code: string }> {
  const s = await jsonOf(await call("/api/enroll/start", { method: "POST", json: { name: "c" + ++seq, pubkey: PUBKEY } }, E()));
  expect((await call("/api/enroll/hardware", { method: "POST", json: { device_code: s.device_code, virtual: false, parts } }, E())).status).toBe(200);
  return s;
}
const approve = (user_code: string, email: string) => call("/app/api/enrollments/approve", { method: "POST", as: email, json: { user_code } }, E());
/** A connected computer with hardware; `blocked` blocks it. */
async function computer(blocked = false) {
  const p = await person();
  const parts = hardware();
  const s = await asking(parts);
  expect((await approve(s.user_code, p.email)).status).toBe(200);
  const id = (await jsonOf(await call("/api/enroll/poll", { method: "POST", json: { device_code: s.device_code } }, E()))).device_id as string;
  if (blocked) expect((await call(`${A}/devices/${id}/block`, { method: "POST", as: ADMIN, json: { confirm_own: true } }, E())).status).toBe(200);
  return { ...p, device: id, parts };
}
async function refusal(): Promise<string> {
  const c = await computer(true);
  const s = await asking(c.parts);
  expect((await approve(s.user_code, c.email)).status).toBe(409);
  return (await q("SELECT id FROM hardware_refusals WHERE user_code = ?1", s.user_code).first<string>("id"))!;
}
async function release(): Promise<string> {
  const version = `0.12.${++seq}`;
  const manifest = JSON.stringify({ version, files: {} });
  const pair = await signedRelease(manifest);
  const sig = btoa(String.fromCharCode(...new Uint8Array(await crypto.subtle.sign({ name: "Ed25519" }, pair.privateKey, new TextEncoder().encode(manifest))))) + "\n";
  await env.BLOBS.put(`agent/${version}/manifest.json`, manifest);
  await env.BLOBS.put(`agent/${version}/manifest.json.sig`, sig);
  resetTargetCache();
  return version;
}
const mail = { host: "smtp.example.org", port: 465, username: "alice@example.org", password: "made-up mail password", from_name: "foxsync", from_address: "foxsync@example.org" };
const saveMail = async () => expect((await call(`${A}/mail`, { method: "PUT", as: ADMIN, json: mail }, E())).status).toBe(200);
const signup = async () => {
  const email = freshEmail("asks");
  expect((await call("/app/api/signup", { method: "POST", as: email })).status).toBeLessThan(300);
  return encodeURIComponent(email);
};

/** An invitation waiting for its person, without a mail. */
const invited = async (): Promise<string> => {
  const email = freshEmail("inv");
  expect((await call(`${A}/invites`, { method: "POST", as: ADMIN, json: { people: [{ email }], send_mail: false } }, E())).status).toBe(200);
  return email;
};
const newInvite: Case = async () => ({ path: "invites", json: { people: [{ email: freshEmail("new") }], send_mail: false } });
const OFF = { keep_last: 0, keep_hourly: 0, keep_daily: 0, keep_weekly: 0, keep_monthly: 0, keep_yearly: 0 };
const newGroup = () => ({ name: "g" + ++seq, rules: OFF, limit_bytes: null });
const group = async () => jsonOf(await call(`${A}/backup/groups`, { method: "POST", as: ADMIN, json: newGroup() }, E()));
/** A change that waits and can be taken back: a smaller storage limit. */
const waiting = async () => {
  const r = await call(`${A}/accounts/${(await person()).id}/quota`, { method: "PUT", as: ADMIN, json: { quota_bytes: 2 ** 28 } }, E());
  return (await jsonOf(r)).change_id as string;
};

/** Connecting on the page needs a server without the three secrets, and a Cloudflare that has lists. */
const PAGE = (): TestEnv => new Proxy(E(), { get: (t, p) => (typeof p === "string" && p.startsWith("CF_") ? undefined : Reflect.get(t, p)) });
const lists = (async (input: RequestInfo | URL) => {
  const url = String(input);
  if (url.includes("/tokens/verify")) return Response.json({ success: true, result: { status: "active" } });
  if (url.includes("/items")) return Response.json({ success: true, result: [], result_info: { total_count: 0 } });
  return Response.json({ success: true, result: { id: LIST, name: "l", type: "EMAIL" } });
}) as typeof fetch;
const connectIt: Case = async () => {
  setListFetchForTests(lists);
  return { path: "access-list/connect", json: { token: TOKEN, account_id: ACCOUNT, list_id: LIST }, env: PAGE() };
};
const connected = async () => {
  const c = await connectIt();
  expect((await call(`${A}/${c.path}`, { method: "POST", as: ADMIN, json: c.json }, c.env)).status).toBe(200);
};

interface Req {
  env?: TestEnv;
  path: string;
  json?: unknown;
}
type Case = () => Promise<Req>;

const retention: Case = async () => {
  const cfg = await jsonOf(await call(`${A}/retention`, { as: ADMIN }, E()));
  return { path: "retention", json: { default: { ...cfg.default.rules, keep_last: 100 + ++seq, limit_bytes: cfg.default.limit_bytes } } };
};
const groupMembers: Case = async () => ({ path: `backup/groups/${(await group()).id}/members`, json: { add_accounts: [(await person()).id] } });
const renameOne: Case = async () => ({ path: `accounts/${(await person()).id}`, json: { name: "Kari Example" } });
const cancel: Case = async () => ({ path: `backup/changes/${await waiting()}/cancel`, json: {} });
const targetPut: Case = async () => ({ path: "update-target", json: { version: await release() } });
const targetClear: Case = async () => {
  await q("INSERT OR REPLACE INTO update_target (id, version, rollback, updated_at, updated_by) VALUES (1, '0.12.0', 0, 1, 'x')").run();
  return { path: "update-target" };
};
const channel: Case = async () => ({ path: "update-channel", json: { channel: "beta" } });
const blockIt: Case = async () => ({ path: `devices/${(await computer()).device}/block`, json: { confirm_own: true } });
const unblockIt: Case = async () => ({ path: `devices/${(await computer(true)).device}/unblock`, json: {} });
const allowIt: Case = async () => ({ path: `refusals/${await refusal()}/allow`, json: {} });
const revokeIt: Case = async () => ({ path: `devices/${(await computer()).device}` });

/** Keyed by the route; `path` in the answer is below /app/api/admin/ or /api/admin/. Several cases: several write paths. */
async function aReport(): Promise<string> {
  const number = crypto.randomUUID().slice(0, 6);
  await q("INSERT INTO problem_reports (number, account_id, device_id, device_name, version, words, body, at) VALUES (?1, 'a', 'd', 'Work', '1', 'x', '{}', ?2)", number, Date.now()).run();
  return number;
}

const CASES: Record<string, Case[]> = {
  [`PUT ${A}/diag/request`]: [
    async () => {
      return { path: "diag/request", json: { account_id: (await person()).id, ask: true } };
    },
  ],
  [`POST ${A}/accounts/:id/disable`]: [async () => ({ path: `accounts/${(await person()).id}/disable`, json: {} })],
  [`POST ${A}/accounts/:id/enable`]: [
    async () => {
      const p = await person();
      await q("UPDATE accounts SET disabled_at = 1 WHERE id = ?1", p.id).run();
      return { path: `accounts/${p.id}/enable`, json: {} };
    },
  ],
  [`POST ${A}/accounts/:id/identities`]: [async () => ({ path: `accounts/${(await person()).id}/identities`, json: { email: freshEmail("more") } })],
  [`DELETE ${A}/accounts/:id/identities/:email`]: [
    async () => {
      const p = await person();
      const more = freshEmail("less");
      await q("INSERT INTO identities (email, account_id, created_at) VALUES (?1, ?2, 1)", more, p.id).run();
      return { path: `accounts/${p.id}/identities/${encodeURIComponent(more)}` };
    },
  ],
  [`PUT ${A}/accounts/:id/quota`]: [async () => ({ path: `accounts/${(await person()).id}/quota`, json: { quota_bytes: 2 ** 30 } })],
  [`PUT ${A}/accounts/:id/update-channel`]: [async () => ({ path: `accounts/${(await person()).id}/update-channel`, json: { channel: "beta" } })],
  [`POST ${A}/accounts/:id/keys/:kid/verifier/reset`]: [
    async () => {
      const email = freshEmail("key");
      const dev: Dev = await enrollDevice("k" + ++seq, email);
      await newProfile(dev);
      const k = await q("SELECT k.account_id AS a, k.key_id AS k FROM account_keys k JOIN identities i ON i.account_id = k.account_id WHERE i.email = ?1", email).first<{ a: string; k: string }>();
      return { path: `accounts/${k!.a}/keys/${k!.k}/verifier/reset`, json: { force: true } };
    },
  ],
  [`POST ${A}/accounts/:id/merge`]: [async () => ({ path: `accounts/${(await person()).id}/merge`, json: { source: (await person()).id } })],
  [`POST ${A}/accounts/:id/delete`]: [
    async () => {
      const p = await person();
      return { path: `accounts/${p.id}/delete`, json: { confirm: p.email } };
    },
  ],
  [`POST ${A}/signups/:email/approve`]: [async () => ({ path: `signups/${await signup()}/approve`, json: { name: "New" + ++seq } })],
  [`POST ${A}/signups/:email/deny`]: [async () => ({ path: `signups/${await signup()}/deny`, json: {} })],
  [`POST ${A}/admins`]: [async () => ({ path: "admins", json: { email: freshEmail("adm") } })],
  [`DELETE ${A}/admins/:email`]: [
    async () => {
      const email = freshEmail("adm");
      await q("INSERT INTO admins (email, added_by, added_at) VALUES (?1, 'x', 1)", email).run();
      return { path: `admins/${encodeURIComponent(email)}` };
    },
  ],
  // the second case of each approves a request that is waiting: approving writes on its own
  [`POST ${A}/invites`]: [newInvite, async () => ({ path: "invites", json: { people: [{ email: decodeURIComponent(await signup()) }], send_mail: false } })],
  [`POST /api/admin/invites`]: [newInvite, async () => ({ path: "invites", json: { people: [{ email: decodeURIComponent(await signup()) }], send_mail: false } })],
  [`POST ${A}/invites/:email/resend`]: [
    async () => {
      await saveMail();
      return { path: `invites/${encodeURIComponent(await invited())}/resend`, json: {} };
    },
  ],
  [`POST ${A}/invites/resend-failed`]: [
    async () => {
      await saveMail();
      await q("UPDATE invites SET mail_state = 'failed', mail_error = 'unreachable' WHERE email = ?1", await invited()).run();
      return { path: "invites/resend-failed", json: {} };
    },
  ],
  [`POST ${A}/invites/retry`]: [async () => ({ path: "invites/retry", json: {} })],
  [`DELETE ${A}/invites/:email`]: [async () => ({ path: `invites/${encodeURIComponent(await invited())}` })],
  [`POST ${A}/access-list/connect`]: [connectIt],
  [`DELETE ${A}/access-list/connection`]: [
    async () => {
      await connected();
      return { path: "access-list/connection", env: PAGE() };
    },
  ],
  [`DELETE ${A}/access-list/former/:id`]: [
    async () => {
      await q("INSERT OR IGNORE INTO access_list_parked (list_id, email, parked_at) VALUES ('', ?1, ?2)", freshEmail("parked"), Date.now()).run();
      return { path: "access-list/former/unknown" };
    },
  ],
  [`POST ${A}/access-list/add`]: [async () => ({ path: "access-list/add", json: { emails: [await invited()] } })],
  [`POST ${A}/access-list/remove`]: [
    async () => {
      const email = freshEmail("hand");
      cf.items.push(email);
      return { path: "access-list/remove", json: { emails: [email] } };
    },
  ],
  // its switch is in the module's own database (DESIGN section 101)
  [`PUT ${A}/diag`]: [async () => ({ path: "diag", json: { on: ++seq % 2 === 0 } })],
  [`PUT ${A}/retention`]: [retention],
  [`POST ${A}/accounts/:id/cleanup`]: [async () => ({ path: `accounts/${(await person()).id}/cleanup`, json: {} })],
  [`POST /api/admin/accounts/:id/cleanup`]: [async () => ({ path: `accounts/${(await person()).id}/cleanup`, json: {} })],
  [`POST ${A}/backup/groups`]: [async () => ({ path: "backup/groups", json: newGroup() })],
  [`PUT ${A}/backup/groups/:id`]: [
    async () => {
      const g = await group();
      return { path: `backup/groups/${g.id}`, json: { ...newGroup(), version: g.version } };
    },
  ],
  [`DELETE ${A}/backup/groups/:id`]: [async () => ({ path: `backup/groups/${(await group()).id}`, json: {} })],
  [`POST ${A}/backup/groups/:id/members`]: [groupMembers],
  [`POST /api/admin/backup/groups/:id/members`]: [groupMembers],
  [`POST ${A}/backup/changes/:id/cancel`]: [cancel],
  [`PATCH ${A}/accounts/:id`]: [renameOne],
  [`POST /api/admin/backup/changes/:id/cancel`]: [cancel],
  [`PUT ${A}/mail`]: [
    async () => ({ path: "mail", json: mail }),
    // the saved password stays: another statement
    async () => {
      await saveMail();
      return { path: "mail", json: { ...mail, password: "", from_name: "other" + ++seq } };
    },
  ],
  [`DELETE ${A}/mail`]: [
    async () => {
      await saveMail();
      return { path: "mail" };
    },
  ],
  [`POST ${A}/mail/test`]: [
    async () => {
      await saveMail();
      await q("DELETE FROM audit_log WHERE action = 'mail.test'").run();
      return { path: "mail/test", json: {} };
    },
  ],
  [`PUT ${A}/update-target`]: [targetPut],
  [`PUT /api/admin/update-target`]: [targetPut],
  [`DELETE ${A}/update-target`]: [targetClear],
  [`DELETE /api/admin/update-target`]: [targetClear],
  [`PUT ${A}/update-channel`]: [channel],
  [`PUT /api/admin/update-channel`]: [channel],
  [`POST ${A}/reports/:number/done`]: [async () => ({ path: `reports/${await aReport()}/done`, json: { done: true } })],
  [`DELETE ${A}/reports/:number`]: [async () => ({ path: `reports/${await aReport()}` })],
  [`PUT ${A}/report-mail`]: [async () => ({ path: "report-mail", json: { mail: false } })],
  [`PUT ${A}/privacy`]: [async () => ({ path: "privacy", json: { name: "Alice", contact: "privacy@example.org" } })],
  [`PUT ${A}/costs/prices`]: [async () => ({ path: "costs/prices", json: { prices: { requests: 0.5 }, currency: { code: "NOK", rate: 10 } } })],
  [`PUT ${A}/self-delete`]: [async () => ({ path: "self-delete", json: { allowed: false } })],
  [`PUT /api/admin/self-delete`]: [async () => ({ path: "self-delete", json: { allowed: false } })],
  [`PUT ${A}/min-main-version`]: [
    async () => ({ path: "min-main-version", json: { version: await release() } }),
    async () => ({ path: "min-main-version", json: { version: null } }),
  ],
  [`POST ${A}/devices/:did/block`]: [blockIt],
  [`POST /api/admin/devices/:did/block`]: [blockIt],
  [`POST ${A}/devices/:did/unblock`]: [unblockIt],
  [`POST /api/admin/devices/:did/unblock`]: [unblockIt],
  [`POST ${A}/refusals/:rid/allow`]: [allowIt],
  [`POST /api/admin/refusals/:rid/allow`]: [allowIt],
  [`DELETE ${A}/devices/:did`]: [revokeIt],
  [`DELETE /api/admin/devices/:did`]: [revokeIt],
};

// ---- taking the rights away in the middle ----

/** What the router itself writes before a route runs: who was last seen. */
const BOOKKEEPING = /^UPDATE (identities SET last_login_at|devices SET (last_seen_at|agent_version))/;

/** `e` whose database runs `first` once, before the first write of the route (a `run`, or a `batch` that writes). */
function beforeWrite(e: TestEnv, first: () => Promise<unknown>): { env: TestEnv; fired: () => boolean } {
  let fired = false;
  const fire = async () => {
    if (fired) return;
    fired = true;
    await first();
  };
  const real = new WeakMap<object, { s: D1PreparedStatement; sql: string }>();
  const wrap = (s: D1PreparedStatement, sql: string): D1PreparedStatement => {
    const w = {
      bind: (...v: unknown[]) => wrap(s.bind(...v), sql),
      first: (col?: string) => (col === undefined ? s.first() : s.first(col)),
      all: () => s.all(),
      raw: () => s.raw(),
      run: async () => {
        if (!BOOKKEEPING.test(sql.trim())) await fire();
        return s.run();
      },
    } as unknown as D1PreparedStatement;
    real.set(w, { s, sql });
    return w;
  };
  const db = {
    prepare: (sql: string) => wrap(e.DB.prepare(sql), sql),
    batch: async (list: D1PreparedStatement[]) => {
      const of = list.map((x) => real.get(x)!);
      // a batch that only reads is not a write
      if (of.some((x) => !/^\s*(SELECT|WITH)\b/.test(x.sql))) await fire();
      return e.DB.batch(of.map((x) => x.s));
    },
  } as unknown as D1Database;
  return { env: new Proxy(e, { get: (t, p) => (p === "DB" ? db : Reflect.get(t, p)) }), fired: () => fired };
}

/** Every row but the administrators', without the columns that only say when somebody was last seen. */
async function database(): Promise<string> {
  const { results } = await env.DB.prepare(
    "SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' AND name NOT LIKE '\\_cf_%' ESCAPE '\\' AND name NOT IN ('d1_migrations', 'admins') ORDER BY name",
  ).all<{ name: string }>();
  const seen = ["last_login_at", "sub", "last_seen_at", "agent_version", "agent_version_at"];
  const out: string[] = [];
  for (const { name } of results) {
    for (const row of (await env.DB.prepare(`SELECT * FROM ${name}`).all()).results) {
      for (const c of seen) delete (row as Record<string, unknown>)[c];
      out.push(`${name} ${JSON.stringify(row)}`);
    }
  }
  const diag = await env.DIAG_DB!.prepare("SELECT k, v FROM diag_meta").all();
  out.push(...diag.results.map((row) => `diag_meta ${JSON.stringify(row)}`));
  // nothing on the Cloudflare login list either
  return [...out.sort(), ...[...cf.items].sort()].join("\n");
}

async function send(route: string, req: Req, admin: { email: string; dev: Dev }, e: TestEnv) {
  const [method, pattern] = route.split(" ") as [string, string];
  const computer = pattern.startsWith("/api/");
  const path = (computer ? "/api/admin/" : A + "/") + req.path;
  return call(path, { method, json: req.json, ...(computer ? { token: admin.dev.access } : { as: admin.email }) }, e);
}

beforeAll(async () => void (await diagDB(baseEnv()))); // the module makes its tables itself
beforeEach(() => {
  setMailTransportForTests(new FakeSmtp({ password: mail.password }).transport);
  cf.items = [];
  setListFetchForTests(fakeFetch);
});
afterEach(() => {
  setMailTransportForTests(null);
  setReleasePubkeyForTests(null);
  setListFetchForTests(null);
});

describe("administrator writes", () => {
  const routes = adminWrites();

  it("has a case or a reason for every one", () => {
    expect(routes.length).toBeGreaterThan(25);
    expect(routes.filter((r) => !CASES[r] && !EXEMPT[r])).toEqual([]);
    expect([...Object.keys(CASES), ...Object.keys(EXEMPT)].filter((r) => !routes.includes(r))).toEqual([]);
  });

  describe.each(Object.keys(CASES))("%s", (route) => {
    it("works for an administrator, and not for one whose rights went while it was under way", { timeout: 60_000 }, async () => {
      for (const make of CASES[route]!) {
        const email = freshEmail("boss");
        const dev = await enrollDevice("boss" + ++seq, email);
        const rights = () => q("INSERT OR IGNORE INTO admins (email, added_by, added_at) VALUES (?1, 'x', 1)", email).run();
        await rights();

        const first = await make();
        const good = await send(route, first, { email, dev }, first.env ?? E());
        expect(good.status, await good.clone().text()).toBeLessThan(300);

        const req = await make();
        const before = await database();
        const trap = beforeWrite(req.env ?? E(), () => q("DELETE FROM admins WHERE email = ?1", email).run());
        const r = await send(route, req, { email, dev }, trap.env);
        expect({ fired: trap.fired(), status: r.status, body: await r.text() }).toEqual({ fired: true, status: 403, body: expect.stringContaining("forbidden") });
        expect(await database()).toBe(before);
      }
    });
  });
});

