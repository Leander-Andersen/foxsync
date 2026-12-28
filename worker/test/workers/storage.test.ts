// The storage pages (where an account's bytes are) and "Clean up now" for one profile.
import { env } from "cloudflare:workers";
import { describe, expect, it } from "vitest";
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

const A = "/app/api/admin";
const storage = async (acc: string) => jsonOf(await call(`${A}/accounts/${acc}/storage`, asAdmin));
const sum = (parts: { now: number; older: number; freeable: number }[], k: "now" | "older" | "freeable") => parts.reduce((n, p) => n + p[k], 0);
const cleanup = async (acc: string, profile_id?: string) => call(`${A}/accounts/${acc}/cleanup`, { method: "POST", ...asAdmin, json: profile_id ? { profile_id } : {} });

/** An account with two profiles of four versions each, keep-last 2, the wait over. */
async function two() {
  await setDefault({ keep_last: 10 });
  const s = await scenario([["a"], ["a", "b"], ["c"], ["d"]]);
  const pid2 = await newProfile(s.dev);
  let base: string | null = null;
  const snaps2: string[] = [];
  for (let i = 0; i < 4; i++) {
    const blob = await putBlob(s.dev, new Uint8Array(500 + i));
    base = await commit(s.dev, pid2, base, [blob]);
    snaps2.push(base);
  }
  await q("UPDATE snapshots SET created_at = ?1 WHERE profile_id = ?2", s.now - 90 * DAY, pid2).run();
  await q("UPDATE blobs SET created_at = ?1, last_seen_at = ?1", s.now - 60 * DAY).run();
  await setDefault({ keep_last: 2 });
  return { ...s, pid2, snaps2 };
}

describe("account storage", () => {
  it("adds up to the stored bytes, per profile and class", async () => {
    const s = await two();
    const st = await storage(s.acc);
    expect(st.used_bytes).toBe(await used(s.acc));
    expect(sum(st.parts, "now") + sum(st.parts, "older") + sum(st.parts, "freeable")).toBe(st.used_bytes);
    const p1 = st.parts.find((p: { profile_id: string }) => p.profile_id === s.pid);
    // head d + its manifest; c stays with its manifest; a, b and two manifests go
    expect([p1.now, p1.older, p1.freeable]).toEqual([BLOB + 64, BLOB + 64, 2 * BLOB + 2 * 64]);
    expect(st.profiles.map((p: { versions: number; removable: number }) => [p.versions, p.removable])).toEqual([[4, 2], [4, 2]]);
    expect(st.removable).toBe(4);
    await resetDefault();
  });

  it("clean-up of one profile frees exactly what was said, and never a current version; then the rest", async () => {
    const s = await two();
    const before = await storage(s.acc);
    const p1 = before.parts.find((p: { profile_id: string }) => p.profile_id === s.pid);
    const out = await jsonOf(await cleanup(s.acc, s.pid));
    expect(out.snapshots_removed).toBe(2);
    expect(out.bytes_before - out.bytes_after).toBe(p1.freeable);
    expect(await left(s.pid)).toEqual(s.snaps.slice(2));
    expect(await left(s.pid2)).toEqual(s.snaps2);
    const mid = await storage(s.acc);
    const all = await jsonOf(await cleanup(s.acc));
    expect(all.bytes_before - all.bytes_after).toBe(sum(mid.parts, "freeable"));
    expect(await left(s.pid2)).toEqual(s.snaps2.slice(2));
    const after = await storage(s.acc);
    expect(sum(after.parts, "freeable")).toBe(0);
    expect(sum(after.parts, "now")).toBe(sum(before.parts, "now"));
    await resetDefault();
  });

  it("is refused for somebody else's profile, a normal person and an unknown account", async () => {
    const s = await two();
    const other = await scenario([["x"]]);
    expect((await cleanup(s.acc, other.pid)).status).toBe(404);
    expect((await call(`${A}/accounts/${s.acc}/storage`, { as: s.email })).status).toBe(403);
    expect((await call(`${A}/accounts/${s.acc}/storage`, { as: other.email })).status).toBe(403);
    expect((await call(`/api/admin/accounts/${s.acc}/storage`, { token: other.dev.access })).status).toBe(403);
    expect((await call(`${A}/accounts/${s.acc}/cleanup`, { method: "POST", as: s.email, json: {} })).status).toBe(403);
    expect((await call(`${A}/accounts/01ARZ3NDEKTSV4RRFFQ69G5FAV/storage`, asAdmin)).status).toBe(404);
    expect(await left(s.pid)).toEqual(s.snaps);
    // the other account's bytes are not in this one's
    expect((await storage(other.acc)).parts.map((p: { profile_id: string }) => p.profile_id)).toEqual([other.pid]);
    await resetDefault();
  });

  it("a group shows its accounts with their stored bytes", async () => {
    const s = await two();
    const g = await jsonOf(await call(`${A}/backup/groups`, { method: "POST", ...asAdmin, json: { name: "Sizes " + s.acc.slice(-8), rules: { ...OFF, keep_last: 10 }, limit_bytes: null } }));
    expect((await call(`${A}/backup/groups/${g.id}/members`, { method: "POST", ...asAdmin, json: { add_accounts: [s.acc], accept_deletions: true } })).status).toBe(200);
    const st = await jsonOf(await call(`${A}/backup/groups/${g.id}/storage`, asAdmin));
    expect(st.accounts.map((a: { id: string; bytes: number }) => [a.id, a.bytes])).toEqual([[s.acc, await used(s.acc)]]);
    expect((await call(`${A}/backup/groups/${g.id}/storage`, { as: s.email })).status).toBe(403);
    await resetDefault();
  });
});
