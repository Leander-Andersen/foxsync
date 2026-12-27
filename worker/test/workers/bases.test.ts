import { env } from "cloudflare:workers";
import { describe, expect, it } from "vitest";
import { runCron } from "../../src/gc";
import { ADMIN, call, enrollDevice, ensureAccount, freshEmail, jsonOf, newProfile, putBlob, type Dev } from "./helpers";

const DAY = 86_400_000;
const GIB = 1024 ** 3;
const q = (sql: string, ...v: unknown[]) => env.DB.prepare(sql).bind(...v);
const OFF = { keep_last: 0, keep_hourly: 0, keep_daily: 0, keep_weekly: 0, keep_monthly: 0, keep_yearly: 0 };

async function commit(d: Dev, pid: string, layer: string, base: string | null, blobs: string[]) {
  const manifest = await putBlob(d, new Uint8Array(64));
  const r = await call(`/api/profiles/${pid}/layers/${layer}/commits`, {
    method: "POST",
    token: d.access,
    json: { base, manifest_blob: manifest, size: 1, blobs: [...blobs, manifest] },
  });
  expect(r.status).toBe(201);
  return (await jsonOf(r)).id as string;
}

/** An account with one profile, a chain of n snapshots on the common layer, a week apart, oldest first; keep-last 2. */
async function scenario(n = 6) {
  const email = freshEmail("bases");
  const dev = await enrollDevice("Work", email);
  const acc = await ensureAccount(email);
  const pid = await newProfile(dev, "Shop");
  const snaps: string[] = [];
  let base: string | null = null;
  for (let i = 0; i < n; i++) {
    base = await commit(dev, pid, "common", base, [await putBlob(dev, new Uint8Array(1000))]);
    snaps.push(base);
  }
  const now = Date.now();
  for (let i = 0; i < n; i++) await q("UPDATE snapshots SET created_at = ?1 WHERE id = ?2", now - (n - i) * 7 * DAY, snaps[i]).run();
  await q("UPDATE blobs SET created_at = ?1, last_seen_at = ?1", now - 60 * DAY).run();
  const r = await call("/app/api/admin/retention", {
    method: "PUT",
    as: ADMIN,
    json: { default: { ...OFF, keep_last: 10, limit_bytes: 20 * GIB }, overrides: { [acc]: { keep_last: 2 } } },
  });
  expect(r.status).toBe(200);
  // these tests look at what the run prunes once the day's wait after a tightening is over (backupgroups.test.ts has the wait)
  await env.DB.batch([q("UPDATE accounts SET prune_hold_until = NULL"), q("UPDATE backup_changes SET until = 1")]);
  return { email, dev, acc, pid, snaps, now };
}
const report = (d: Dev, bases: unknown) => call("/api/bases", { method: "PUT", token: d.access, json: { bases } });
const left = async (pid: string) =>
  (await q("SELECT id FROM snapshots WHERE profile_id = ?1 ORDER BY created_at, id", pid).all<{ id: string }>()).results.map((r) => r.id);
const rows = async (dev: Dev) =>
  (await q("SELECT profile_id, layer, snapshot_id FROM device_bases WHERE device_id = ?1", dev.deviceId).all<any>()).results;

describe("PUT /api/bases", () => {
  it("stores, replaces and validates", async () => {
    const s = await scenario(3);
    let r = await report(s.dev, [{ profile_id: s.pid, layer: "common", snapshot_id: s.snaps[0] }]);
    expect(r.status).toBe(200);
    expect((await jsonOf(r)).count).toBe(1);
    expect(await rows(s.dev)).toEqual([{ profile_id: s.pid, layer: "common", snapshot_id: s.snaps[0] }]);
    // replace: the old row drops, the new one stays
    r = await report(s.dev, [{ profile_id: s.pid, layer: "common", snapshot_id: s.snaps[1] }]);
    expect((await jsonOf(r)).count).toBe(1);
    expect((await rows(s.dev)).map((x: any) => x.snapshot_id)).toEqual([s.snaps[1]]);
    // an empty list clears
    expect((await report(s.dev, [])).status).toBe(200);
    expect(await rows(s.dev)).toEqual([]);

    // malformed: 400 and nothing changes
    const good = { profile_id: s.pid, layer: "common", snapshot_id: s.snaps[1] };
    await report(s.dev, [good]);
    for (const bad of [
      [{ ...good, profile_id: "nope" }],
      [{ ...good, snapshot_id: "nope" }],
      [{ ...good, layer: "bogus" }],
      [good, good],
      "x",
      Array.from({ length: 501 }, () => good),
    ]) {
      expect((await report(s.dev, bad)).status, JSON.stringify(bad).slice(0, 60)).toBe(400);
    }
    expect((await call("/api/bases", { method: "PUT", token: s.dev.access, json: { nope: 1 } })).status).toBe(400);
    expect((await rows(s.dev)).length).toBe(1);

    // wrong layer, unknown snapshot: skipped silently
    r = await report(s.dev, [
      { profile_id: s.pid, layer: "firefox", snapshot_id: s.snaps[0] },
      { profile_id: s.pid, layer: "common", snapshot_id: "01ARZ3NDEKTSV4RRFFQ69G5FAV" },
    ]);
    expect(r.status).toBe(200);
    expect((await jsonOf(r)).count).toBe(0);
    expect(await rows(s.dev)).toEqual([]);
  });

  it("skips a profile of another account", async () => {
    const a = await scenario(2);
    const other = await enrollDevice("Alice", freshEmail("bases"));
    const r = await report(other, [{ profile_id: a.pid, layer: "common", snapshot_id: a.snaps[0] }]);
    expect(r.status).toBe(200);
    expect((await jsonOf(r)).count).toBe(0);
    expect(await rows(other)).toEqual([]);
  });

  it("needs a device token", async () => {
    expect((await call("/api/bases", { method: "PUT", json: { bases: [] } })).status).toBe(401);
  });
});

describe("retention and reported bases", () => {
  it("a reported base survives a prune pass, an unreported one of the same age does not", async () => {
    const s = await scenario(6);
    expect((await report(s.dev, [{ profile_id: s.pid, layer: "common", snapshot_id: s.snaps[1] }])).status).toBe(200);
    await runCron(env as any, s.now);
    expect(await left(s.pid)).toEqual([s.snaps[1], s.snaps[4], s.snaps[5]]);
    // the pinned snapshot is still loadable
    expect((await call(`/api/snapshots/${s.snaps[1]}`, { token: s.dev.access })).status).toBe(200);
  });

  it("a revoked device's base no longer protects", async () => {
    const s = await scenario(6);
    const other = await enrollDevice("Home", s.email);
    expect((await report(other, [{ profile_id: s.pid, layer: "common", snapshot_id: s.snaps[1] }])).status).toBe(200);
    expect((await call(`/app/api/devices/${other.deviceId}`, { method: "DELETE", as: s.email })).status).toBeLessThan(300);
    await runCron(env as any, s.now);
    expect(await left(s.pid)).toEqual([s.snaps[4], s.snaps[5]]);
  });
});
