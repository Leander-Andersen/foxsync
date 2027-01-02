// What an account uses is counted and priced (design section 121).
import { env } from "cloudflare:workers";
import { createExecutionContext, waitOnExecutionContext } from "cloudflare:test";
import { describe, expect, it } from "vitest";
import worker from "../../src/index";
import { flushUsage, metered, newTally, record, resetMeter, utcDay } from "../../src/meter";
import { PRICES, priced } from "../../src/prices";
import { moveUsageStmts, usageNightly } from "../../src/costs";
import { ADMIN, ORIGIN, USER, baseEnv, call, enrollDevice, ensureAccount, freshEmail, jsonOf, newProfile, putBlob } from "./helpers";

const A = "/app/api/admin";
const rowOf = (account: string) => env.DB.prepare("SELECT * FROM usage_counters WHERE account_id = ?1 AND day = ?2").bind(account, utcDay(Date.now())).first<Record<string, number>>();
const accountOf = async (email: string) => (await env.DB.prepare("SELECT account_id AS id FROM identities WHERE email = ?1").bind(email).first<{ id: string }>())!.id;
const wipe = async () => {
  resetMeter();
  await env.DB.prepare("DELETE FROM usage_counters").run();
};

describe("counting", () => {
  it("a sync counts to the computer's account, the Durable Object's part too; sign-in and administration are shared", async () => {
    const email = freshEmail("count");
    const d = await enrollDevice("Work", email);
    const pid = await newProfile(d, "Main");
    const manifest = await putBlob(d);
    await wipe();
    const res = await call(`/api/profiles/${pid}/layers/common/commits`, { method: "POST", token: d.access, json: { base: null, manifest_blob: manifest, size: 100, blobs: [] } });
    expect(res.status).toBe(201);
    await putBlob(d);
    await call(`${A}/accounts`, { as: ADMIN });
    await call("/api/enroll", { method: "POST", json: {} });
    await flushUsage(baseEnv());
    const mine = (await rowOf(await accountOf(email)))!;
    expect(mine.requests).toBe(2); // the commit and the upload
    expect(mine.do_requests).toBe(1);
    expect(mine.do_written).toBeGreaterThan(0);
    expect(mine.d1_read).toBeGreaterThan(5);
    expect(mine.d1_written).toBeGreaterThan(5);
    expect(mine.r2_a).toBeGreaterThanOrEqual(1);
    expect(mine.r2_b).toBeGreaterThanOrEqual(1); // the object looks for the manifest
    expect(mine.log_events).toBeGreaterThan(mine.requests!);
    expect(mine.d1_bytes).toBeGreaterThan(10_000);
    const shared = (await rowOf(""))!;
    expect(shared.requests).toBe(2);
    expect((await env.DB.prepare("SELECT do_bytes FROM layer_heads WHERE profile_id = ?1").bind(pid).first<{ do_bytes: number }>())!.do_bytes).toBeGreaterThan(0);
  });

  it("is written in one batch, a row per account and day, and counts that write as shared work", async () => {
    await wipe();
    const email = freshEmail("batch");
    const d = await enrollDevice("Shop", email);
    await wipe();
    let batches = 0;
    const real = baseEnv();
    const e = new Proxy(real, {
      get: (t, k) => (k === "DB" ? new Proxy(t.DB, { get: (db, p) => (p === "batch" ? (s: D1PreparedStatement[]) => (batches++, db.batch(s)) : typeof p === "symbol" ? undefined : (Reflect.get(db, p) as Function).bind(db)) }) : Reflect.get(t, k)),
    });
    for (let i = 0; i < 20; i++) await call("/api/devices/me/variants", { method: "PUT", token: d.access, json: [] });
    expect((await env.DB.prepare("SELECT COUNT(*) AS n FROM usage_counters").first<{ n: number }>())!.n).toBe(0); // nothing is written per request
    await flushUsage(e);
    expect(batches).toBe(1);
    expect((await rowOf(await accountOf(email)))!.requests).toBe(20);
    await flushUsage(baseEnv());
    expect((await rowOf(""))!.meter_rows).toBeGreaterThan(0);
  });

  it("sets one write for later, which the requests until then ride on", async () => {
    await wipe();
    const e = new Proxy(baseEnv(), { get: (t, k) => (k === "METER_DELAY_MS" ? "20" : Reflect.get(t, k)) });
    const waits: Promise<unknown>[] = [];
    const ctx = { waitUntil: (p: Promise<unknown>) => void waits.push(p), passThroughOnException: () => undefined } as unknown as ExecutionContext;
    for (let i = 0; i < 3; i++) record(e, { ...newTally(), requests: 1 }, ctx);
    expect(waits).toHaveLength(1);
    await Promise.all(waits);
    expect((await rowOf(""))!.requests).toBe(3);
  });

  it("with many accounts waiting the writes come further apart", async () => {
    await wipe();
    const e = new Proxy(baseEnv(), { get: (t, k) => (k === "METER_DELAY_MS" ? "20" : Reflect.get(t, k)) });
    const waits: Promise<unknown>[] = [];
    const ctx = { waitUntil: (p: Promise<unknown>) => void waits.push(p), passThroughOnException: () => undefined } as unknown as ExecutionContext;
    const t0 = Date.now();
    record(e, { ...newTally(), requests: 1 }, ctx, t0);
    await Promise.all(waits.splice(0));
    await flushUsage(e, t0); // nothing left
    for (let i = 0; i < 60; i++) record(e, { ...newTally(), requests: 1, account: "01" + String(i).padStart(24, "0") });
    record(e, { ...newTally(), requests: 1 }, ctx, t0 + 60_000);
    expect(waits).toHaveLength(0); // 61 rows: not before five minutes have gone
    record(e, { ...newTally(), requests: 1 }, ctx, t0 + 6 * 60_000);
    expect(waits).toHaveLength(1);
    await Promise.all(waits);
  });

  it("a whole request through the worker with an execution context is written when it ends", async () => {
    await wipe();
    const e = new Proxy(baseEnv(), { get: (t, k) => (k === "METER_DELAY_MS" ? "1" : Reflect.get(t, k)) });
    const ctx = createExecutionContext();
    await worker.fetch(new Request(ORIGIN + "/privacy"), e, ctx);
    await waitOnExecutionContext(ctx);
    expect((await rowOf(""))!.requests).toBe(1);
  });

  it("first() answers as before through the counted database", async () => {
    const db = metered(baseEnv(), newTally()).DB;
    expect(await db.prepare("SELECT 1 AS a").first("a")).toBe(1);
    expect(await db.prepare("SELECT 1 AS a WHERE 0").first()).toBeNull();
    await expect(db.prepare("SELECT 1 AS a").first("b")).rejects.toThrow("COLUMN");
  });

  it("goes with a merged account to the one that stays, and is not written for a deleted one", async () => {
    await wipe();
    const a = await ensureAccount(freshEmail("a"));
    const b = await ensureAccount(freshEmail("b"));
    const put = env.DB.prepare("INSERT INTO usage_counters (account_id, day, requests) VALUES (?1, ?2, ?3)");
    await env.DB.batch([put.bind(a, 100, 2), put.bind(b, 100, 5), put.bind(b, 101, 1)]);
    await env.DB.batch(moveUsageStmts(baseEnv(), a, b));
    expect((await env.DB.prepare("SELECT day, requests FROM usage_counters ORDER BY day").all()).results).toEqual([{ day: 100, requests: 7 }, { day: 101, requests: 1 }]);
    record(baseEnv(), { ...newTally(), account: "01AAAAAAAAAAAAAAAAAAAAAAAA", requests: 1 });
    await flushUsage(baseEnv());
    expect(await rowOf("01AAAAAAAAAAAAAAAAAAAAAAAA")).toBeNull();
  });
});

describe("prices", () => {
  it("every price has where and nothing is given away", () => {
    for (const p of PRICES) if (p.id !== "mail") expect(p.link, p.id).toMatch(/^https:\/\/developers\.cloudflare\.com\//);
    const s = { prices: {}, assumptions: {}, currency: null };
    expect(priced({ requests: 1 }, s)[0]!.usd).toBeCloseTo(0.3e-6, 12); // the first request costs like any other
    expect(priced({ requests: 2e6 }, { ...s, prices: { requests: 1 } })[0]!.usd).toBe(2);
  });

  it("the page adds up: lines, parts, accounts and the shared part", async () => {
    await wipe();
    const email = freshEmail("page");
    const id = await ensureAccount(email);
    const today = utcDay(Date.now());
    await env.DB.batch([
      env.DB.prepare("UPDATE accounts SET used_bytes = 2000000000 WHERE id = ?1").bind(id),
      env.DB.prepare("UPDATE server_settings SET value = ?1 WHERE key = 'usage_since'").bind(String(Date.now() - 40 * 86_400_000)),
      env.DB.prepare("INSERT INTO usage_counters (account_id, day, requests, d1_read, d1_written, r2_a, mails) VALUES (?1, ?2, 1000000, 2000000, 3000000, 4000000, 5000)").bind(id, today),
      env.DB.prepare("INSERT INTO usage_counters (account_id, day, requests) VALUES ('', ?1, 2000000)").bind(today),
    ]);
    const j = await jsonOf(await call(`${A}/costs`, { as: ADMIN }));
    const a = j.accounts.find((x: any) => x.id === id);
    const d = await jsonOf(await call(`${A}/costs/${id}`, { as: ADMIN }));
    const usd = (line: string) => d.periods.last30.lines.find((l: any) => l.id === line)?.usd ?? 0;
    expect(usd("requests")).toBeCloseTo(0.3, 3);
    expect(usd("cpu")).toBeCloseTo(0.1, 3); // 1 M requests at 5 ms
    expect(usd("d1_written")).toBeCloseTo(3, 1);
    expect(usd("r2_a")).toBeCloseTo(18, 1);
    expect(usd("r2_storage")).toBeCloseTo(0.037, 5); // 2 GB
    expect(usd("mail")).toBe(0);
    expect(a.last30.total).toBeCloseTo(d.periods.last30.lines.reduce((n: number, l: any) => n + l.usd, 0), 6);
    expect(j.periods.last30.total).toBeCloseTo(j.periods.last30.shared.total + j.accounts.reduce((n: number, x: any) => n + x.last30.total, 0), 6);
    expect(j.periods.last30.shared.parts.plan).toBe(5);
    expect(j.accounts[0].id).toBe(id);
    const days = new Date(Date.UTC(new Date().getUTCFullYear(), new Date().getUTCMonth() + 1, 0)).getUTCDate();
    const elapsed = (Date.now() - Date.UTC(new Date().getUTCFullYear(), new Date().getUTCMonth(), 1)) / 86_400_000;
    expect((a.projected.parts.requests / a.month.parts.requests)).toBeCloseTo(days / Math.max(elapsed, 1 / 24), 1);
    expect(j.since).toBeLessThan(Date.now());
  });

  it("an administrator sets a price, an assumption and a currency, and takes them back", async () => {
    const put = (body: unknown, as = ADMIN) => call(`${A}/costs/prices`, { method: "PUT", as, json: body });
    expect((await put({ prices: { requests: 1 } }, USER)).status).toBe(403);
    const j = await jsonOf(await put({ prices: { requests: 1, mail: 2 }, assumptions: { cpu_ms_per_request: 2 }, currency: { code: "NOK", rate: 11 } }));
    expect(j.prices.find((p: any) => p.id === "requests")).toMatchObject({ price: 1, list: 0.3, changed: true });
    expect(j.currency).toEqual({ code: "NOK", rate: 11 });
    const back = await jsonOf(await put({ prices: { requests: null }, currency: null }));
    expect(back.prices.find((p: any) => p.id === "requests")).toMatchObject({ price: 0.3, changed: false });
    expect(back.prices.find((p: any) => p.id === "mail").price).toBe(2);
    expect(back.assumptions[0].value).toBe(2);
    expect(back.currency).toBeNull();
    for (const bad of [{ prices: { nothing: 1 } }, { prices: { requests: -1 } }, { prices: { requests: "1" } }, { currency: { code: "nok", rate: 1 } }, { currency: { code: "NOK", rate: 0 } }])
      expect((await put(bad)).status, JSON.stringify(bad)).toBe(400);
  });

  it("the nightly run notes the size of the release files and drops counts older than 13 months", async () => {
    await wipe();
    await env.BLOBS.put("agent/9.9.9/foxsync", new Uint8Array(1234));
    await env.DB.prepare("INSERT INTO usage_counters (account_id, day, requests) VALUES ('', 1, 1)").run();
    await usageNightly(baseEnv(), Date.now());
    expect((await env.DB.prepare("SELECT day, r2_shared_bytes FROM usage_counters").all()).results).toEqual([{ day: utcDay(Date.now()), r2_shared_bytes: 1234 }]);
  });
});
