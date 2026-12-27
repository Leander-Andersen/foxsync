// What the diagnostics module must not do (DESIGN section 101): keep what a no or a removal forbids, turn a merged
// account's no into a yes, or let a few computers break the administrator's page.
import { env } from "cloudflare:workers";
import { beforeEach, describe, expect, it } from "vitest";
import { cleanup, diagDB, KEEP_MS, MAX_EVENTS_PER_ACCOUNT_DAY, MAX_VERSIONS_PER_DAY } from "../../src/diag/store";
import { ADMIN, baseEnv, call, ensureAccount, enrollDevice, freshEmail, jsonOf, type Dev, type TestEnv } from "./helpers";

const event = (over: Record<string, unknown> = {}) => ({
  time: Math.floor(Date.now() / 1000), version: "0.12.0-b.7", os: "linux", os_version: "7.0.14", arch: "amd64", browser: "firefox", step: "push", code: "offline", count: 3, ...over,
});
const state = async (d: Dev) => jsonOf(await call("/api/diag", { token: d.access }));
const choose = (d: Dev, on: boolean) => call("/api/diag/choice", { method: "PUT", token: d.access, json: { on } });
const send = async (d: Dev, events: unknown, e?: TestEnv, answered?: number) =>
  call("/api/diag/events", { method: "POST", token: d.access, json: { answered: answered ?? (await state(d)).answered, events } }, e);
const stored = async () => (await env.DIAG_DB!.prepare("SELECT * FROM diag_events").all()).results;
const device = () => enrollDevice(undefined, freshEmail("dlimit"));

/** The environment with DIAG_DB replaced. */
const withDiag = (db: unknown): TestEnv => new Proxy(baseEnv(), { get: (t, k) => (k === "DIAG_DB" ? db : Reflect.get(t, k)) });
/** DIAG_DB with something happening just before a batch runs. */
function before(fn: () => Promise<unknown>) {
  const db = env.DIAG_DB!;
  let done = false;
  return new Proxy(db, {
    get(t, k) {
      if (k === "batch")
        return async (s: D1PreparedStatement[]) => {
          if (!done && s.length < 7) {
            done = true;
            await fn();
          }
          return t.batch(s);
        };
      const v = Reflect.get(t, k);
      return typeof v === "function" ? v.bind(t) : v;
    },
  });
}
const broken = { prepare() { throw new Error("D1_ERROR: down"); }, batch() { throw new Error("D1_ERROR: down"); } };

beforeEach(async () => {
  const db = (await diagDB(baseEnv()))!;
  await db.batch([db.prepare("DELETE FROM diag_events"), db.prepare("DELETE FROM diag_choices"), db.prepare("DELETE FROM diag_usage"), db.prepare("DELETE FROM diag_meta WHERE k = 'server_on'")]);
});

describe("diagnostics limits", () => {
  it("a no that arrives while a report is being stored leaves nothing stored", async () => {
    const d = await device();
    await choose(d, true);
    await send(d, [event()], withDiag(before(() => choose(d, false))));
    expect((await state(d)).choice).toBe("off");
    expect(await stored()).toHaveLength(0);
  });

  it("a computer removed while its report is being stored leaves nothing stored", async () => {
    const d = await device();
    await choose(d, true);
    await send(d, [event()], withDiag(before(() => call("/api/devices/me", { method: "DELETE", token: d.access }))));
    expect(await stored()).toHaveLength(0);
  });

  it("a merge stores nothing for an account whose owner said no", async () => {
    const no = await device();
    const yes = await device();
    await choose(no, false);
    await choose(yes, true);
    await send(yes, [event()]);
    const idNo = await ensureAccount(no.email);
    expect((await call(`/app/api/admin/accounts/${idNo}/merge`, { method: "POST", as: ADMIN, json: { source: await ensureAccount(yes.email) } })).status).toBe(200);
    expect((await state(no)).choice).toBe("off");
    expect((await stored()).filter((r) => r.account_id === idNo)).toHaveLength(0);
  });

  it("a merge while the diagnostics database fails does not turn a no into a yes", async () => {
    const yes = await device();
    const no = await device();
    await choose(yes, true);
    await choose(no, false);
    const idYes = await ensureAccount(yes.email);
    const r = await call(`/app/api/admin/accounts/${idYes}/merge`, { method: "POST", as: ADMIN, json: { source: await ensureAccount(no.email) } }, withDiag(broken));
    expect(r.status).toBe(200);
    // the computer whose owner said no
    expect((await state(no)).choice).not.toBe("on");
    expect((await send(no, [event()])).status).toBe(409);
  });

  it("invented versions of a few computers do not break the administrator's page", async () => {
    const db = env.DIAG_DB!;
    // what 20 computers of one account may store in 14 days: 500 a day each, every one with another valid version
    await db.prepare(
      `WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i < 139999)
       INSERT INTO diag_events (account_id, device_id, received_at, at, version, os, os_version, arch, browser, step, code, kind, count, duration_ms, files, bytes, memory_mb)
       SELECT 'a', 'd' || (i % 20), ?1, ?1, (1000 + i / 9000) || '.' || (1000 + i % 9000) || '.1000-b.100', 'linux', '1', 'amd64', 'none', 'push', 'other', '', 1, 0, 0, 0, 0 FROM n`,
    ).bind(Date.now()).run();
    const r = await call("/app/api/admin/diag", { as: ADMIN });
    const body = await r.text();
    expect(r.status).toBe(200);
    expect(body.length).toBeLessThan(1_000_000);
  }, 60_000);

  it("the names of all computers are shown when more than 500 reported", async () => {
    const d = await enrollDevice("DESKTOP", freshEmail("dlimit"));
    await choose(d, true);
    await send(d, [event()]);
    await env.DIAG_DB!.prepare(
      `WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i < 599)
       INSERT INTO diag_events (account_id, device_id, received_at, at, version, os, os_version, arch, browser, step, code, kind, count, duration_ms, files, bytes, memory_mb)
       SELECT 'a', '00000000000000000000000' || (100 + i), 1, 1, '0.12.0', 'linux', '1', 'amd64', 'none', 'push', 'other', '', 1, 0, 0, 0, 0 FROM n`,
    ).run();
    const v = await jsonOf(await call("/app/api/admin/diag", { as: ADMIN }));
    expect(v.events.find((e: any) => e.device_id === d.deviceId).computer).toBe("DESKTOP");
  });

  it("a failing diagnostics database never fails removing a computer, and reports nothing personal", async () => {
    const d = await device();
    const e = withDiag(broken);
    expect((await call("/api/diag", { token: d.access }, e)).status).toBe(500);
    expect((await call("/api/devices/me", { method: "DELETE", token: d.access }, e)).status).toBe(200);
  });

  it("an account never sees or changes another one's", async () => {
    const a = await device();
    const b = await device();
    await choose(a, true);
    await send(a, [event()]);
    await choose(b, false);
    expect(await stored()).toHaveLength(1);
    expect((await state(a)).choice).toBe("on");
    for (const path of ["/app/api/admin/diag", "/app/api/admin/diag?computer=" + a.deviceId]) expect((await call(path, { as: b.email })).status).toBe(403);
    expect((await call("/api/diag/events", { token: b.access })).status).toBe(405);
    // a website request without the same-origin sign changes nothing
    expect((await call("/app/api/diag/choice", { method: "PUT", as: a.email, json: { on: false }, headers: { origin: "https://evil.example.org" } })).status).toBe(403);
  });

  it("a removed computer and a disabled account cannot report", async () => {
    const d = await device();
    await choose(d, true);
    await call("/api/devices/me", { method: "DELETE", token: d.access });
    expect((await send(d, [event()])).status).toBe(401);
    const x = await device();
    await choose(x, true);
    const id = await ensureAccount(x.email);
    const r = await call(`/app/api/admin/accounts/${id}/disable`, { method: "POST", as: ADMIN });
    expect(r.status).toBe(200); expect((await send(x, [event()])).status).toBe(403);
  });

  it("limits side by side, odd numbers, and the time that is kept", async () => {
    const d = await device();
    await choose(d, true);
    const batch = Array.from({ length: 50 }, () => event());
    const all = await Promise.all(Array.from({ length: 20 }, () => send(d, batch)));
    expect(all.filter((r) => r.status === 200)).toHaveLength(10);
    expect(await stored()).toHaveLength(500);
    await env.DIAG_DB!.batch([env.DIAG_DB!.prepare("DELETE FROM diag_events"), env.DIAG_DB!.prepare("DELETE FROM diag_usage")]);
    const now = Date.now();
    expect((await send(d, [event({ time: 9e15, count: 1e308, bytes: 1e300, files: -5, duration_ms: 1.5, memory_mb: "9" }), event({ time: 1 }), event({ time: Math.floor(now / 1000) - 20 * 86400 })])).status).toBe(200);
    const rows = await stored();
    await cleanup(baseEnv(), now + KEEP_MS + 60_000);
    expect(await stored()).toHaveLength(0);
  });

  it("refuses a report collected before the answer that holds now", async () => {
    const d = await device();
    await choose(d, true);
    const first = (await state(d)).answered;
    await choose(d, true);
    expect((await state(d)).answered).toBe(first); // the same answer again is the same answer
    await choose(d, false);
    await choose(d, true);
    expect((await state(d)).answered).toBeGreaterThan(first);
    expect((await send(d, [event()], undefined, first)).status).toBe(409);
    expect((await call("/api/diag/events", { method: "POST", token: d.access, json: { events: [event()] } })).status).toBe(409);
    expect(await stored()).toHaveLength(0);
  });

  it("keeps a report sent twice once", async () => {
    const d = await device();
    await choose(d, true);
    await send(d, [event({ id: 77 })]);
    expect((await send(d, [event({ id: 77 }), event({ id: 78 })])).status).toBe(200);
    expect(await stored()).toHaveLength(2);
  });

  it("limits the versions of a computer and the events of an account", async () => {
    const d = await device();
    await choose(d, true);
    await send(d, Array.from({ length: 30 }, (_, i) => event({ version: `0.12.${i}` })));
    await send(d, [event({ version: "9.9.9" }), event({ version: "0.12.0" })]);
    expect(await stored()).toHaveLength(MAX_VERSIONS_PER_DAY + 1);
    const day = Math.floor(Date.now() / 86_400_000);
    await env.DIAG_DB!.prepare("UPDATE diag_usage SET events = ?1 WHERE device_id LIKE 'account:%' AND day = ?2").bind(MAX_EVENTS_PER_ACCOUNT_DAY, day).run();
    expect((await send(d, [event()])).status).toBe(429);
  });

  it("merges two yes into a yes that the computers of both can send under", async () => {
    const a = await device();
    const b = await device();
    await choose(a, true);
    await choose(b, true);
    const id = await ensureAccount(a.email);
    expect((await call(`/app/api/admin/accounts/${id}/merge`, { method: "POST", as: ADMIN, json: { source: await ensureAccount(b.email) } })).status).toBe(200);
    for (const d of [a, b]) {
      expect((await state(d)).choice).toBe("on");
      expect((await send(d, [event()])).status).toBe(200);
    }
  });

  it("does not switch for the whole server when the audit line cannot be written", async () => {
    const d = await device();
    const db = new Proxy(env.DB, {
      get(t, k) {
        if (k === "prepare")
          return (sql: string) => {
            if (sql.includes("INTO audit_log")) throw new Error("D1_ERROR: full");
            return t.prepare(sql);
          };
        const v = Reflect.get(t, k);
        return typeof v === "function" ? v.bind(t) : v;
      },
    });
    const bare = new Proxy(baseEnv(), { get: (t, k) => (k === "DB" ? db : Reflect.get(t, k)) });
    expect((await call("/app/api/admin/diag", { method: "PUT", as: ADMIN, json: { on: false } }, bare)).status).toBe(500);
    expect((await state(d)).server_on).toBe(true);
  });
});
