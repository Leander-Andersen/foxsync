import { env } from "cloudflare:workers";
import { describe, expect, it } from "vitest";
import { fullSetOf } from "../../src/do";
import { runCron } from "../../src/gc";
import { MIGRATIONS } from "../../src/migrations";
import { profileStub } from "../../src/profiles";
import { reconcileQuotas } from "../../src/quota";
import { backfillUsageDaily, recordUsageDaily } from "../../src/usageDaily";
import { ADMIN, call, enrollDevice, ensureAccount, freshEmail, jsonOf, newProfile, putBlob, type Dev } from "./helpers";

const DAY = 86_400_000;
const GIB = 1024 ** 3;
const q = (sql: string, ...v: unknown[]) => env.DB.prepare(sql).bind(...v);
const BLOB = 1000;
const OFF = { keep_last: 0, keep_hourly: 0, keep_daily: 0, keep_weekly: 0, keep_monthly: 0, keep_yearly: 0 };

async function commit(d: Dev, pid: string, base: string | null, blobs: string[]) {
  const manifest = await putBlob(d, new Uint8Array(64));
  const r = await call(`/api/profiles/${pid}/layers/common/commits`, {
    method: "POST",
    token: d.access,
    json: { base, manifest_blob: manifest, size: 1, blobs: [...blobs, manifest] },
  });
  expect(r.status).toBe(201);
  return (await jsonOf(r)).id as string;
}

/** An account with one profile whose common layer is a chain of snapshots s0..sn; sets are lists of blob names. */
async function scenario(sets: string[][], opts: { quota?: number | null } = {}) {
  const email = freshEmail("ret");
  const dev = await enrollDevice("d", email);
  const acc = await ensureAccount(email);
  const pid = await newProfile(dev);
  const ids = new Map<string, string>();
  const blob = async (name: string) => {
    if (!ids.has(name)) ids.set(name, await putBlob(dev, new Uint8Array(BLOB)));
    return ids.get(name)!;
  };
  const snaps: string[] = [];
  let base: string | null = null;
  for (const set of sets) {
    base = await commit(dev, pid, base, await Promise.all(set.map(blob)));
    snaps.push(base);
  }
  // a week apart, oldest first; every blob old enough for the GC grace
  const now = Date.now();
  for (let i = 0; i < snaps.length; i++) await q("UPDATE snapshots SET created_at = ?1 WHERE id = ?2", now - (snaps.length - i) * 7 * DAY, snaps[i]).run();
  await q("UPDATE blobs SET created_at = ?1, last_seen_at = ?1", now - 60 * DAY).run();
  if (opts.quota !== undefined) await q("UPDATE accounts SET quota_bytes = ?1 WHERE id = ?2", opts.quota, acc).run();
  return { email, dev, acc, pid, snaps, ids, now };
}

const used = async (acc: string) => (await q("SELECT used_bytes AS n FROM accounts WHERE id = ?1", acc).first<{ n: number }>())!.n;
const left = async (pid: string) =>
  (await q("SELECT id FROM snapshots WHERE profile_id = ?1 ORDER BY created_at, id", pid).all<{ id: string }>()).results.map((r) => r.id);
const blobExists = async (id: string) => (await q("SELECT 1 AS x FROM blobs WHERE id = ?1", id).first()) !== null;
const asAdmin = { as: ADMIN };

async function setDefault(rules: Partial<typeof OFF> = {}, limit = 20 * GIB) {
  const r = await call("/app/api/admin/retention", { method: "PUT", ...asAdmin, json: { default: { ...OFF, ...rules, limit_bytes: limit } } });
  expect(r.status).toBe(200);
  await endWait();
}
// these tests look at what the run prunes once the day's wait after a tightening is over (backupgroups.test.ts has the wait)
const endWait = () => env.DB.batch([q("UPDATE accounts SET prune_hold_until = NULL"), q("UPDATE backup_changes SET until = 1")]);
const resetDefault = () => q("DELETE FROM retention_settings").run();

describe("migration 0012", () => {
  it("is applied and creates the three tables", async () => {
    await ensureAccount(freshEmail("mig"));
    expect(MIGRATIONS.map((m) => m.name)).toContain("0012_retention.sql");
    const applied = (await q("SELECT name FROM d1_migrations WHERE name = '0012_retention.sql'").first()) !== null;
    expect(applied).toBe(true);
    for (const t of ["retention_settings", "account_retention", "usage_daily"]) {
      expect(await q("SELECT 1 AS x FROM sqlite_master WHERE type = 'table' AND name = ?1", t).first(), t).not.toBeNull();
    }
    // the singleton constraint and nullable per-account columns
    await q("INSERT OR REPLACE INTO account_retention (account_id, keep_last, updated_at) VALUES ('x', NULL, 1)").run();
    await q("DELETE FROM account_retention WHERE account_id = 'x'").run();
    await expect(
      q("INSERT INTO retention_settings (id, keep_last, keep_hourly, keep_daily, keep_weekly, keep_monthly, keep_yearly, updated_at) VALUES (2,1,1,1,1,1,1,1)").run(),
    ).rejects.toThrow();
  });
});

describe("admin-only access", () => {
  it("every new route is 403 for a normal user and refuses non-admin writes", async () => {
    const email = freshEmail("ret");
    await enrollDevice("d", email);
    const acc = await ensureAccount(email);
    const body = { default: { ...OFF, limit_bytes: 20 * GIB } };
    const calls: [string, string, unknown?][] = [
      ["GET", "/app/api/admin/retention"],
      ["PUT", "/app/api/admin/retention", body],
      ["POST", "/app/api/admin/retention/preview", {}],
      ["POST", `/app/api/admin/accounts/${acc}/cleanup`, {}],
    ];
    for (const [m, p, b] of calls) {
      const r = await call(p, { method: m, as: email, ...(b === undefined ? {} : { json: b }) });
      expect(r.status, `${m} ${p}`).toBe(403);
    }
    // nothing was stored
    expect(await q("SELECT 1 AS x FROM retention_settings").first()).toBeNull();
    // and an admin gets through
    expect((await call("/app/api/admin/retention", asAdmin)).status).toBe(200);
  });
});

describe("configuration", () => {
  it("serves the built-in defaults, validates input, stores the default and overrides, and audits", async () => {
    await resetDefault();
    const g = await jsonOf(await call("/app/api/admin/retention", asAdmin));
    expect(g.default.rules).toEqual({ keep_last: 10, keep_hourly: 24, keep_daily: 14, keep_weekly: 8, keep_monthly: 12, keep_yearly: 2 });
    expect(g.default.limit_bytes).toBe(20 * GIB);
    expect(g.stored).toBe(false);

    const email = freshEmail("ret");
    const acc = await ensureAccount(email);
    const put = (json: unknown) => call("/app/api/admin/retention", { method: "PUT", ...asAdmin, json });
    const ok = { ...OFF, keep_daily: 7, limit_bytes: 5 * GIB };
    for (const bad of [
      { ...ok, keep_last: -1 },
      { ...ok, keep_daily: 1001 },
      { ...ok, keep_weekly: 1.5 },
      { ...ok, keep_monthly: "3" },
      { ...ok, keep_yearly: null },
      { ...ok, limit_bytes: 100 * 1024 * 1024 - 1 },
      { ...ok, limit_bytes: 10 * 1024 ** 4 + 1 },
      { ...ok, limit_bytes: null },
    ]) {
      expect((await put({ default: bad })).status, JSON.stringify(bad)).toBe(400);
    }
    expect((await put({ default: ok, overrides: { [acc]: { keep_last: 1001 } } })).status).toBe(400);
    expect((await put({ default: ok, overrides: { [acc]: { limit_bytes: 5 } } })).status).toBe(400);
    expect((await put({ default: ok, overrides: { "01ARZ3NDEKTSV4RRFFQ69G5FAV": {} } })).status).toBe(404);
    expect((await put({ default: ok, overrides: { nope: {} } })).status).toBe(400);
    expect((await put({})).status).toBe(400);
    // the boundaries are accepted
    expect((await put({ default: { ...ok, limit_bytes: 100 * 1024 * 1024 } })).status).toBe(200);
    expect((await put({ default: { ...OFF, keep_last: 1000, limit_bytes: 10 * 1024 ** 4 } })).status).toBe(200);

    expect((await put({ default: ok, overrides: { [acc]: { keep_last: 3, keep_daily: 0, limit_bytes: 2 * GIB } } })).status).toBe(200);
    const g2 = await jsonOf(await call("/app/api/admin/retention", asAdmin));
    expect(g2.stored).toBe(true);
    expect(g2.default.rules.keep_daily).toBe(7);
    expect(g2.default.limit_bytes).toBe(5 * GIB);
    const row = g2.accounts.find((a: any) => a.id === acc);
    expect(row.override.rules).toEqual({ keep_last: 3, keep_hourly: null, keep_daily: 0, keep_weekly: null, keep_monthly: null, keep_yearly: null });
    expect(row.override.limit_bytes).toBe(2 * GIB);

    // devices see the effective rules and limit (read-only)
    const dev = await enrollDevice("d2", email);
    const ov = await jsonOf(await call("/api/overview", { token: dev.access }));
    expect(ov.account.usage.storage_bytes_limit).toBe(2 * GIB);
    expect(ov.account.usage.retention.rules).toEqual({ keep_last: 3, keep_hourly: 0, keep_daily: 0, keep_weekly: 0, keep_monthly: 0, keep_yearly: 0 });
    expect(ov.account.usage.retention.rules_overridden).toBe(true);

    // clearing the override: an empty entry inherits everything
    expect((await put({ default: ok, overrides: { [acc]: {} } })).status).toBe(200);
    const ov2 = await jsonOf(await call("/api/overview", { token: dev.access }));
    expect(ov2.account.usage.storage_bytes_limit).toBe(5 * GIB);
    expect(ov2.account.usage.retention.rules.keep_daily).toBe(7);
    expect(ov2.account.usage.retention.rules_overridden).toBe(false);
    expect(await q("SELECT 1 AS x FROM account_retention WHERE account_id = ?1", acc).first()).toBeNull();

    const audit = await jsonOf(await call("/app/api/admin/audit?limit=30", asAdmin));
    expect(audit.entries.some((e: any) => e.action === "retention.update" && e.actor_email === ADMIN)).toBe(true);
    await resetDefault();
  });

  it("the default storage limit applies to the upload gate", async () => {
    await setDefault({}, 100 * 1024 * 1024);
    const dev = await enrollDevice("d", freshEmail("ret"));
    const r = await call("/api/blobs/" + "a".repeat(64), { method: "PUT", token: dev.access, body: new Uint8Array(1000) });
    expect(r.status).toBe(201);
    const ov = await jsonOf(await call("/api/overview", { token: dev.access }));
    expect(ov.account.usage.storage_bytes_limit).toBe(100 * 1024 * 1024);
    await resetDefault();
  });
});

describe("pruning by the rules", () => {
  it("per-account override rules prune per group, keep the head and the newest, and the cron applies them", async () => {
    await resetDefault();
    const s = await scenario([["a"], ["b"], ["c"], ["d"], ["e"], ["f"]]);
    await call("/app/api/admin/retention", {
      method: "PUT",
      ...asAdmin,
      json: { default: { ...OFF, keep_last: 10, limit_bytes: 20 * GIB }, overrides: { [s.acc]: { keep_last: 2 } } },
    });
    // these tests look at what the run prunes once the day's wait after a tightening is over (backupgroups.test.ts has the wait)
    await endWait();
    // a rollback makes an old snapshot the head: it must survive although keep-last 2 would drop it
    expect((await profileStub(env as any, s.pid).setHead(s.pid, "common", s.snaps[1]!)).status).toBe("ok");
    await runCron(env as any, s.now);
    expect(await left(s.pid)).toEqual([s.snaps[1], s.snaps[4], s.snaps[5]]);
    await reconcileQuotas(env as any, s.now);
    // a and the manifests of the dropped ones are gone; b is the head's blob, e and f belong to survivors
    expect(await blobExists(s.ids.get("a")!)).toBe(false);
    expect(await blobExists(s.ids.get("b")!)).toBe(true);
    expect(await blobExists(s.ids.get("c")!)).toBe(false);
    expect(await blobExists(s.ids.get("f")!)).toBe(true);
    // the surviving deltas still resolve to the right sets
    const snap = await call(`/api/snapshots/${s.snaps[4]}`, { token: s.dev.access });
    expect(snap.status).toBe(200);
    await q("DELETE FROM account_retention WHERE account_id = ?1", s.acc).run();
    await resetDefault();
  });

  it("with every rule off nothing is pruned", async () => {
    await setDefault({}, 20 * GIB);
    const s = await scenario([["a"], ["b"], ["c"]]);
    await runCron(env as any, s.now);
    expect(await left(s.pid)).toEqual(s.snaps);
    await resetDefault();
  });
});

describe("storage limit step", () => {
  it("prunes the oldest snapshots until the freed bytes fit, counts shared chunks once, never touches the head", async () => {
    await setDefault({}, 20 * GIB);
    // s0:{a,b} s1:{b,c} s2:{c,d} s3:{d,e}; 5 blobs of 1000 + 4 manifests of 64
    const s = await scenario([["a", "b"], ["b", "c"], ["c", "d"], ["d", "e"]], { quota: 3300 });
    expect(await used(s.acc)).toBe(5 * BLOB + 4 * 64);
    await runCron(env as any, s.now);
    await reconcileQuotas(env as any, s.now);
    // dropping s0 frees only a (b is shared with s1): 5256 - 1064 = 4192; dropping s1 frees b: 3128 <= 3300
    expect(await left(s.pid)).toEqual([s.snaps[2], s.snaps[3]]);
    expect(await used(s.acc)).toBe(3 * BLOB + 2 * 64);
    expect(await blobExists(s.ids.get("a")!)).toBe(false);
    expect(await blobExists(s.ids.get("b")!)).toBe(false);
    for (const k of ["c", "d", "e"]) expect(await blobExists(s.ids.get(k)!), k).toBe(true);
    const head = (await jsonOf(await call(`/api/profiles/${s.pid}/layers/common/head`, { token: s.dev.access }))).head;
    expect(head).toBe(s.snaps[3]);
    // a restore of the head still lists all its blobs
    const set = await fullSetOf(env.DB, s.snaps[3]!);
    expect([...set].sort()).toEqual([s.ids.get("d")!, s.ids.get("e")!].sort());
    await resetDefault();
  });

  it("when heads alone exceed the limit it stops at the head and the newest, and uploads stay refused", async () => {
    await setDefault({}, 20 * GIB);
    const s = await scenario([["a"], ["b"], ["c"]], { quota: 200 });
    await runCron(env as any, s.now);
    await reconcileQuotas(env as any, s.now);
    expect(await left(s.pid)).toEqual([s.snaps[2]]);
    expect(await used(s.acc)).toBe(BLOB + 64);
    const r = await call("/api/blobs/" + "b".repeat(64), { method: "PUT", token: s.dev.access, body: new Uint8Array(50) });
    expect(r.status).toBe(429);
    expect((await jsonOf(r)).error).toBe("quota_exceeded");
    await resetDefault();
  });

  it("the cleanup route does the same for one account immediately, and the preview predicted it exactly", async () => {
    await setDefault({}, 20 * GIB);
    const s = await scenario([["a", "b"], ["b", "c"], ["c", "d"], ["d", "e"]], { quota: 3300 });
    const other = await scenario([["x"], ["y"], ["z"]], { quota: 100 }); // would also be pruned by a cron
    const pv = await jsonOf(await call("/app/api/admin/retention/preview", { method: "POST", ...asAdmin, json: {} }));
    const mine = pv.accounts.find((a: any) => a.account_id === s.acc);
    expect(mine).toMatchObject({ used_bytes: 5256, projected_bytes: 3128, snapshots_now: 4, snapshots_after: 2, limit_bytes: 3300, removed_by_limit: 2 });
    expect(mine.head_bytes).toBe(2 * BLOB + 64);
    const r = await call(`/app/api/admin/accounts/${s.acc}/cleanup`, { method: "POST", ...asAdmin, json: {} });
    expect(r.status).toBe(200);
    const out = await jsonOf(r);
    expect(out).toMatchObject({ snapshots_removed: 2, bytes_before: 5256, bytes_after: mine.projected_bytes });
    expect(await left(s.pid)).toEqual([s.snaps[2], s.snaps[3]]);
    // the other account was not touched by that call
    expect(await left(other.pid)).toEqual(other.snaps);
    expect((await call(`/app/api/admin/accounts/01ARZ3NDEKTSV4RRFFQ69G5FAV/cleanup`, { method: "POST", ...asAdmin, json: {} })).status).toBe(404);
    await resetDefault();
  });
});

describe("preview", () => {
  async function dump() {
    const tables = ["snapshots", "snapshot_blobs", "blobs", "blob_owners", "accounts", "retention_settings", "account_retention", "usage_daily", "audit_log", "layer_heads", "profile_refs", "gc_state"];
    const out: Record<string, unknown> = {};
    for (const t of tables) out[t] = (await q(`SELECT * FROM ${t} ORDER BY 1, 2`).all()).results;
    return JSON.stringify(out);
  }

  it("changes nothing, and reports what the posted policy would do", async () => {
    await resetDefault();
    const s = await scenario([["a"], ["b"], ["c"], ["d"], ["e"]]);
    const before = await dump();
    const body = { default: { ...OFF, keep_last: 2, limit_bytes: 20 * GIB }, overrides: { [s.acc]: { keep_last: 3 } } };
    const r = await call("/app/api/admin/retention/preview", { method: "POST", ...asAdmin, json: body });
    expect(r.status).toBe(200);
    const pv = await jsonOf(r);
    expect(await dump()).toBe(before);
    const mine = pv.accounts.find((a: any) => a.account_id === s.acc);
    expect(mine.snapshots_now).toBe(5);
    expect(mine.snapshots_after).toBe(3); // the override (3) wins over the default (2)
    expect(mine.freed_bytes).toBe(2 * (BLOB + 64));
    expect(mine.projected_bytes).toBe(mine.used_bytes - mine.freed_bytes);
    expect(mine.rules.keep_last).toBe(3);
    expect(pv.totals.snapshots_removed).toBeGreaterThanOrEqual(2);
    // validation applies to the preview too
    expect((await call("/app/api/admin/retention/preview", { method: "POST", ...asAdmin, json: { default: { ...OFF, limit_bytes: 1 } } })).status).toBe(400);
    expect(await dump()).toBe(before);
  });

  it("projects growth from usage_daily (least squares) and falls back to new blob bytes", async () => {
    await resetDefault();
    const s = await scenario([["a"], ["b"]], { quota: 20_000 });
    const today = Math.floor(Date.now() / DAY);
    // no history yet: the fallback is the bytes of blobs created in the last 14 days / 14 (none: all were backdated)
    let pv = await jsonOf(await call("/app/api/admin/retention/preview", { method: "POST", ...asAdmin, json: {} }));
    let mine = pv.accounts.find((a: any) => a.account_id === s.acc);
    expect(mine.growth_bytes_per_day).toBe(0);
    expect(mine.full_by).toBeNull();
    await q("UPDATE blobs SET created_at = ?1", Date.now() - DAY).run();
    pv = await jsonOf(await call("/app/api/admin/retention/preview", { method: "POST", ...asAdmin, json: {} }));
    mine = pv.accounts.find((a: any) => a.account_id === s.acc);
    expect(mine.growth_bytes_per_day).toBe(Math.round(mine.used_bytes / 14));
    // history: +500 bytes per day
    for (let i = 0; i < 5; i++) {
      await q("INSERT OR REPLACE INTO usage_daily (account_id, day, used_bytes, snapshot_count) VALUES (?1, ?2, ?3, 2)", s.acc, today - 4 + i, 1000 + i * 500).run();
    }
    pv = await jsonOf(await call("/app/api/admin/retention/preview", { method: "POST", ...asAdmin, json: {} }));
    mine = pv.accounts.find((a: any) => a.account_id === s.acc);
    expect(mine.growth_bytes_per_day).toBe(500);
    const days = Math.ceil((20_000 - mine.projected_bytes) / 500);
    expect(mine.full_by).toBe(new Date(Date.now() + days * DAY).toISOString().slice(0, 10));
    // shrinking usage clamps at 0
    for (let i = 0; i < 5; i++) {
      await q("UPDATE usage_daily SET used_bytes = ?1 WHERE account_id = ?2 AND day = ?3", 5000 - i * 500, s.acc, today - 4 + i).run();
    }
    pv = await jsonOf(await call("/app/api/admin/retention/preview", { method: "POST", ...asAdmin, json: {} }));
    mine = pv.accounts.find((a: any) => a.account_id === s.acc);
    expect(mine.growth_bytes_per_day).toBe(0);
    expect(mine.full_by).toBeNull();
  });

  it("handles several accounts with a few hundred snapshots in one request", async () => {
    await resetDefault();
    const accs: string[] = [];
    // synthetic rows (no R2 needed): 3 accounts x 1 profile x 400 snapshots, chained deltas
    const stmts: D1PreparedStatement[] = [];
    const now = Date.now();
    for (let a = 0; a < 3; a++) {
      const acc = await ensureAccount(freshEmail("bulk"));
      accs.push(acc);
      const pid = `01BULK${a}${acc.slice(8, 25)}`.slice(0, 26).padEnd(26, "0");
      stmts.push(q("INSERT INTO profiles (id, name, created_at, account_id) VALUES (?1, 'bulk', ?2, ?3)", pid, now, acc));
      for (let i = 0; i < 400; i++) {
        const id = `${pid}-S${String(i).padStart(4, "0")}`;
        stmts.push(
          q(
            "INSERT INTO snapshots (id, profile_id, layer, device_id, created_at, size, manifest_blob, ref_parent, ref_base) VALUES (?1, ?2, 'common', 'dev', ?3, 1, ?4, ?5, ?6)",
            id, pid, now - (400 - i) * 3_600_000, "m".repeat(60) + String(i).padStart(4, "0"), i === 0 ? null : `${pid}-S${String(i - 1).padStart(4, "0")}`, i === 0 ? 1 : 0,
          ),
          q("INSERT INTO snapshot_blobs (snapshot_id, blob_id, dead) VALUES (?1, ?2, 0)", id, "b".repeat(60) + String(i).padStart(4, "0")),
        );
      }
      stmts.push(q("INSERT INTO layer_heads (profile_id, layer, snapshot_id, updated_at) VALUES (?1, 'common', ?2, ?3)", pid, `${pid}-S0399`, now));
    }
    for (let i = 0; i < stmts.length; i += 50) await env.DB.batch(stmts.slice(i, i + 50));
    const r = await call("/app/api/admin/retention/preview", { method: "POST", ...asAdmin, json: { default: { ...OFF, keep_last: 10, limit_bytes: 20 * GIB } } });
    expect(r.status).toBe(200);
    const pv = await jsonOf(r);
    for (const acc of accs) {
      const mine = pv.accounts.find((a: any) => a.account_id === acc);
      expect(mine.snapshots_now).toBe(400);
      expect(mine.snapshots_after).toBe(10);
    }
  });
});

describe("usage history", () => {
  it("the cron upserts today's point after pruning", async () => {
    await resetDefault();
    const s = await scenario([["a"], ["b"]]);
    await recordUsageDaily(env as any, s.now);
    await recordUsageDaily(env as any, s.now); // idempotent for one day
    const rows = (await q("SELECT day, used_bytes, snapshot_count FROM usage_daily WHERE account_id = ?1", s.acc).all<any>()).results;
    expect(rows).toHaveLength(1);
    expect(rows[0]).toMatchObject({ day: Math.floor(s.now / DAY), used_bytes: await used(s.acc), snapshot_count: 2 });
  });

  it("backfills past days once from blob and snapshot created_at, without overwriting", async () => {
    await resetDefault();
    const s = await scenario([["a"], ["b"], ["c"]]);
    await q("DELETE FROM gc_state WHERE name = 'usage_backfill_at'").run();
    await q("UPDATE accounts SET created_at = ?1 WHERE id = ?2", s.now - 100 * DAY, s.acc).run();
    // blobs arrived 40, 20 and 10 days ago (the manifests with them)
    const ids = (await q("SELECT o.blob_id AS id FROM blob_owners o WHERE o.account_id = ?1 ORDER BY o.blob_id", s.acc).all<{ id: string }>()).results;
    expect(ids.length).toBeGreaterThan(0);
    await q("UPDATE blobs SET created_at = ?1 WHERE id IN (SELECT blob_id FROM blob_owners WHERE account_id = ?2)", s.now - 40 * DAY, s.acc).run();
    await q("UPDATE blobs SET created_at = ?1 WHERE id = ?2", s.now - 10 * DAY, s.ids.get("c")!).run();
    const today = Math.floor(s.now / DAY);
    await q("INSERT OR REPLACE INTO usage_daily (account_id, day, used_bytes, snapshot_count) VALUES (?1, ?2, 7, 7)", s.acc, today - 1).run();
    const n = await backfillUsageDaily(env as any, s.now);
    expect(n).toBeGreaterThan(50);
    const at = async (d: number) => q("SELECT used_bytes, snapshot_count FROM usage_daily WHERE account_id = ?1 AND day = ?2", s.acc, d).first<any>();
    // 30 days ago: a and b plus manifests; 5 days ago: c as well
    const mid = await at(today - 30);
    const late = await at(today - 5);
    expect(mid.used_bytes).toBeGreaterThanOrEqual(2 * BLOB);
    expect(late.used_bytes).toBe(mid.used_bytes + BLOB);
    expect(late.snapshot_count).toBe(3);
    expect(await at(today - 1)).toMatchObject({ used_bytes: 7, snapshot_count: 7 }); // not overwritten
    expect(await at(today - 95)).toBeNull();
    expect(await backfillUsageDaily(env as any, s.now)).toBe(0); // once
  });
});
