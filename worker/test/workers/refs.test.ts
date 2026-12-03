import { env } from "cloudflare:workers";
import { describe, expect, it } from "vitest";
import { fullSetOf } from "../../src/do";
import { convertLegacySnapshots, foldAndDelete, gcBlobs, pruneSnapshots, runCron } from "../../src/gc";
import { DEFAULT_QUOTA_SNAPSHOT_ROWS } from "../../src/quota";
import { ulid } from "../../src/util";
import { baseEnv, call, enrollDevice, jsonOf, newProfile, putBlob, randHex, type Dev } from "./helpers";

const e = () => baseEnv();
const DAY = 86_400_000;

// Small deterministic PRNG so a failing sequence can be replayed from its seed.
function rng(seed: number) {
  let s = seed >>> 0 || 1;
  return () => {
    s ^= s << 13;
    s >>>= 0;
    s ^= s >>> 17;
    s ^= s << 5;
    s >>>= 0;
    return s / 2 ** 32;
  };
}

async function commitSet(d: Dev, pid: string, layer: string, base: string | null, blobs: string[]) {
  const manifest = await putBlob(d);
  const res = await call(`/api/profiles/${pid}/layers/${layer}/commits`, {
    method: "POST",
    token: d.access,
    json: { base, manifest_blob: manifest, size: 1, blobs: [...blobs, manifest] }, // a real agent lists the manifest too
  });
  // the manifest is not a reference row (the snapshot row keeps it); `declared` is the blob set the snapshot must derive
  return { res, manifest, declared: new Set(blobs) };
}

const setEq = (a: Set<string>, b: Set<string>) => a.size === b.size && [...a].every((x) => b.has(x));
const snapIds = async (pid: string) =>
  (await env.DB.prepare("SELECT id FROM snapshots WHERE profile_id = ?1 ORDER BY id").bind(pid).all<{ id: string }>()).results.map((r) => r.id);

/** Every remaining snapshot has exactly its declared set, and "referenced" (a birth row) equals the union of those sets. */
async function checkInvariant(pid: string, model: Map<string, Set<string>>, where: string) {
  const ids = await snapIds(pid);
  expect(new Set(ids), where + ": snapshot rows").toEqual(new Set(model.keys()));
  const union = new Set<string>();
  for (const id of ids) {
    const got = await fullSetOf(e().DB, id);
    expect(setEq(got, model.get(id)!), `${where}: set of ${id} (${got.size} vs ${model.get(id)!.size})`).toBe(true);
    for (const b of model.get(id)!) union.add(b);
  }
  const births = (
    await env.DB.prepare(
      "SELECT DISTINCT blob_id FROM snapshot_blobs WHERE dead = 0 AND snapshot_id IN (SELECT id FROM snapshots WHERE profile_id = ?1)",
    )
      .bind(pid)
      .all<{ blob_id: string }>()
  ).results.map((r) => r.blob_id);
  expect(setEq(new Set(births), union), `${where}: birth rows vs union of sets`).toBe(true);
  // no reference rows for a snapshot that does not exist, no dangling ref_parent
  const dangling = await env.DB.prepare(
    "SELECT COUNT(*) AS n FROM snapshots s WHERE s.profile_id = ?1 AND s.ref_parent IS NOT NULL AND NOT EXISTS (SELECT 1 FROM snapshots p WHERE p.id = s.ref_parent)",
  )
    .bind(pid)
    .first<{ n: number }>();
  expect(dangling?.n, where + ": dangling ref_parent").toBe(0);
}

describe("snapshot references (DESIGN section 33)", () => {
  it("a commit stores only what changed against its parent", async () => {
    const d = await enrollDevice();
    const pid = await newProfile(d);
    const pool = [] as string[];
    for (let i = 0; i < 20; i++) pool.push(await putBlob(d));
    const c1 = await commitSet(d, pid, "common", null, pool.slice(0, 15));
    const s1 = (await jsonOf(c1.res)).id;
    const c2 = await commitSet(d, pid, "common", s1, [...pool.slice(1, 15), pool[16]!]); // drops 0, adds 16
    const s2 = (await jsonOf(c2.res)).id;
    const n = async (id: string, dead: number) =>
      (await env.DB.prepare("SELECT COUNT(*) AS n FROM snapshot_blobs WHERE snapshot_id = ?1 AND dead = ?2").bind(id, dead).first<{ n: number }>())!.n;
    expect(await n(s1, 0)).toBe(15);
    // c2: birth = pool[16]; death = pool[0]
    expect(await n(s2, 0)).toBe(1);
    expect(await n(s2, 1)).toBe(1);
    expect(setEq(await fullSetOf(e().DB, s2), c2.declared)).toBe(true);
    // an unchanged commit (only a new manifest) adds no rows
    const c3 = await commitSet(d, pid, "common", s2, [...pool.slice(1, 15), pool[16]!]);
    const s3 = (await jsonOf(c3.res)).id;
    expect((await n(s3, 0)) + (await n(s3, 1))).toBe(0);
    const counted = await env.DB.prepare("SELECT n_rows FROM profile_refs WHERE profile_id = ?1").bind(pid).first<{ n_rows: number }>();
    expect(counted?.n_rows).toBe(15 + 2);
  });

  for (const seed of [1, 2, 3, 4, 5, 6]) {
    it(`random commit / rollback / prune / retention sequences keep every snapshot's set (seed ${seed})`, async () => {
      const r = rng(seed * 7919);
      const d = await enrollDevice();
      const pid = await newProfile(d);
      const pool: string[] = [];
      for (let i = 0; i < 40; i++) pool.push(await putBlob(d));
      const model = new Map<string, Set<string>>();
      const manifests = new Map<string, string>();
      let head: string | null = null;
      const layer = "common";

      for (let step = 0; step < 45; step++) {
        const roll = r();
        const ids = [...model.keys()];
        if (roll < 0.55 || ids.length === 0) {
          const k = Math.floor(r() * 16);
          const pick = new Set<string>();
          // mostly similar to the head, like real pushes
          if (head && r() < 0.7) {
            for (const b of model.get(head)!) if (pool.includes(b) && r() < 0.85) pick.add(b);
          }
          while (pick.size < k) pick.add(pool[Math.floor(r() * pool.length)]!);
          const c = await commitSet(d, pid, layer, head, [...pick]);
          expect(c.res.status).toBe(201);
          const id = (await jsonOf(c.res)).id;
          model.set(id, c.declared);
          manifests.set(id, c.manifest);
          head = id;
        } else if (roll < 0.7) {
          const target = ids[Math.floor(r() * ids.length)]!;
          const rb = await call(`/app/api/profiles/${pid}/layers/${layer}/head`, { method: "POST", as: d.email, json: { snapshot: target } });
          expect(rb.status).toBe(200);
          head = target;
        } else {
          const prunable = ids.filter((i) => i !== head);
          const victims = prunable.filter(() => r() < 0.35);
          const n = await foldAndDelete(e(), victims);
          expect(n).toBe(victims.length);
          for (const v of victims) model.delete(v);
        }
        await checkInvariant(pid, model, `seed ${seed} step ${step}`);
      }

      // retention through the cron path: backdate everything, then prune
      const now = Date.now();
      const ids = await snapIds(pid);
      for (const id of ids) {
        const at = now - Math.floor(r() * 120) * DAY - Math.floor(r() * DAY);
        await env.DB.prepare("UPDATE snapshots SET created_at = ?1 WHERE id = ?2").bind(at, id).run();
      }
      const pruned = await pruneSnapshots(e(), now);
      const left = await snapIds(pid);
      expect(left.length + pruned).toBe(ids.length);
      for (const id of ids) if (!left.includes(id)) model.delete(id);
      expect(left).toContain(head!);
      await checkInvariant(pid, model, `seed ${seed} after retention`);

      // the counter matches the rows (the cron recounted it)
      const rows = await env.DB.prepare(
        "SELECT COUNT(*) AS n FROM snapshot_blobs WHERE snapshot_id IN (SELECT id FROM snapshots WHERE profile_id = ?1)",
      )
        .bind(pid)
        .first<{ n: number }>();
      if (pruned > 0) {
        const counted = await env.DB.prepare("SELECT n_rows FROM profile_refs WHERE profile_id = ?1").bind(pid).first<{ n_rows: number }>();
        expect(counted?.n_rows).toBe(rows!.n);
      }

      // a commit on top of whatever the head is still works and is exact (the DO set was rebuilt or kept in step)
      const last = await commitSet(d, pid, layer, head, pool.slice(0, 5));
      expect(last.res.status).toBe(201);
      model.set((await jsonOf(last.res)).id, last.declared);
      await checkInvariant(pid, model, `seed ${seed} final commit`);

      // blob GC: everything outside the union is collected, everything inside is kept
      const union = new Set<string>();
      for (const s of model.values()) for (const b of s) union.add(b);
      for (const id of [...pool, ...manifests.values()]) {
        await env.DB.prepare("UPDATE blobs SET created_at = ?1, last_seen_at = ?1 WHERE id = ?2").bind(now - 3 * DAY, id).run();
      }
      await gcBlobs(e(), now);
      for (const id of pool) {
        const there = (await env.DB.prepare("SELECT 1 AS x FROM blobs WHERE id = ?1").bind(id).first()) !== null;
        expect(there, `seed ${seed} blob ${id.slice(0, 6)} (referenced ${union.has(id)})`).toBe(union.has(id));
      }
      for (const [sid, m] of manifests) {
        // a manifest blob is kept exactly while its snapshot exists
        const there = (await env.BLOBS.head(`blobs/${m.slice(0, 2)}/${m}`)) !== null;
        expect(there, `manifest of ${sid}`).toBe(model.has(sid));
      }
    });
  }

  it("legacy full-set snapshots convert to deltas without changing any snapshot's set; commits and prunes keep working", async () => {
    const r = rng(99);
    const d = await enrollDevice();
    const pid = await newProfile(d);
    const layer = "firefox";
    const pool: string[] = [];
    for (let i = 0; i < 30; i++) pool.push(await putBlob(d));
    const model = new Map<string, Set<string>>();

    // a legacy chain written the way the previous Worker did: a full row set per snapshot, ref_base left at its default 1
    let prev: string | null = null;
    const base = Date.now() - 50 * DAY;
    const chain: string[] = [];
    for (let i = 0; i < 12; i++) {
      const id = ulid(base + i * 3_600_000);
      const man = await putBlob(d);
      const set = new Set<string>([man]);
      for (const b of pool) if (r() < 0.6) set.add(b);
      await env.DB.batch([
        env.DB.prepare("INSERT INTO snapshots (id, profile_id, layer, parent_id, device_id, created_at, size, manifest_blob) VALUES (?1, ?2, ?3, ?4, 'dev', ?5, 1, ?6)").bind(
          id, pid, layer, prev, base + i * 3_600_000, man,
        ),
        env.DB.prepare("INSERT INTO snapshot_blobs (snapshot_id, blob_id) SELECT ?1, value FROM json_each(?2)").bind(id, JSON.stringify([...set])),
      ]);
      model.set(id, set);
      chain.push(id);
      prev = id;
    }
    // a branch: a second child of chain[3]
    const fork = ulid(base + 4 * 3_600_000 + 5);
    {
      const man = await putBlob(d);
      const set = new Set<string>([man, ...pool.slice(0, 7)]);
      await env.DB.batch([
        env.DB.prepare("INSERT INTO snapshots (id, profile_id, layer, parent_id, device_id, created_at, size, manifest_blob) VALUES (?1, ?2, ?3, ?4, 'dev', ?5, 1, ?6)").bind(
          fork, pid, layer, chain[3], base + 4 * 3_600_000 + 5, man,
        ),
        env.DB.prepare("INSERT INTO snapshot_blobs (snapshot_id, blob_id) SELECT ?1, value FROM json_each(?2)").bind(fork, JSON.stringify([...set])),
      ]);
      model.set(fork, set);
    }
    const before = (await env.DB.prepare("SELECT COUNT(*) AS n FROM snapshot_blobs WHERE snapshot_id IN (SELECT id FROM snapshots WHERE profile_id = ?1)").bind(pid).first<{ n: number }>())!.n;
    await checkInvariant(pid, model, "legacy before conversion");

    // the head is the newest legacy snapshot (the Durable Object has it from the old Worker; setHead stands in for that)
    expect((await call(`/app/api/profiles/${pid}/layers/${layer}/head`, { method: "POST", as: d.email, json: { snapshot: chain[11] } })).status).toBe(200);

    // convert in two partial runs (interrupted cron), then fully
    expect(await convertLegacySnapshots(e(), 1)).toBeGreaterThan(0);
    await checkInvariant(pid, model, "legacy after first partial conversion");
    await convertLegacySnapshots(e());
    await checkInvariant(pid, model, "legacy after conversion");
    const bases = (await env.DB.prepare("SELECT COUNT(*) AS n FROM snapshots WHERE profile_id = ?1 AND ref_base = 1").bind(pid).first<{ n: number }>())!.n;
    expect(bases).toBe(1); // only the root keeps a full set
    const after = (await env.DB.prepare("SELECT COUNT(*) AS n FROM snapshot_blobs WHERE snapshot_id IN (SELECT id FROM snapshots WHERE profile_id = ?1)").bind(pid).first<{ n: number }>())!.n;
    expect(after).toBeLessThan(before);
    // converting again is a no-op
    expect(await convertLegacySnapshots(e())).toBe(0);

    // a new commit on the (converted) legacy head: the Durable Object rebuilds the head's set from D1
    const c = await commitSet(d, pid, layer, chain[11]!, pool.slice(0, 10));
    expect(c.res.status).toBe(201);
    const cid = (await jsonOf(c.res)).id;
    model.set(cid, c.declared);
    await checkInvariant(pid, model, "legacy after new commit");

    // prune a legacy middle snapshot that has delta children, and the root (a base with children)
    await foldAndDelete(e(), [chain[5]!, chain[3]!]);
    model.delete(chain[5]!);
    model.delete(chain[3]!);
    await checkInvariant(pid, model, "legacy after pruning the middle");
    await foldAndDelete(e(), [chain[0]!]);
    model.delete(chain[0]!);
    await checkInvariant(pid, model, "legacy after pruning the root");
  });

  it("an unconverted legacy base that is pruned hands its full set to its delta children", async () => {
    // child converted against parent, then the parent (still a base) is pruned
    const d = await enrollDevice();
    const pid = await newProfile(d);
    const pool: string[] = [];
    for (let i = 0; i < 6; i++) pool.push(await putBlob(d));
    const mk = async (id: string, parent: string | null, at: number, set: string[]) => {
      const man = await putBlob(d);
      await env.DB.batch([
        env.DB.prepare("INSERT INTO snapshots (id, profile_id, layer, parent_id, device_id, created_at, size, manifest_blob) VALUES (?1, ?2, 'waterfox', ?3, 'dev', ?4, 1, ?5)").bind(id, pid, parent, at, man),
        env.DB.prepare("INSERT INTO snapshot_blobs (snapshot_id, blob_id) SELECT ?1, value FROM json_each(?2)").bind(id, JSON.stringify([...set, man])),
      ]);
      return new Set([...set, man]);
    };
    const t = Date.now() - 10 * DAY;
    const a = ulid(t), b = ulid(t + 1000);
    const model = new Map<string, Set<string>>();
    model.set(a, await mk(a, null, t, pool.slice(0, 4)));
    model.set(b, await mk(b, a, t + 1000, pool.slice(2, 6)));
    await env.DB.prepare("INSERT INTO layer_heads (profile_id, layer, snapshot_id, updated_at) VALUES (?1, 'waterfox', ?2, ?3)").bind(pid, b, t).run();
    // convert only b (limit: the first batch converts b before a because b is newer, and a has no parent)
    expect(await convertLegacySnapshots(e())).toBe(1);
    await foldAndDelete(e(), [a]);
    model.delete(a);
    await checkInvariant(pid, model, "base pruned");
    const row = await env.DB.prepare("SELECT ref_base, ref_parent FROM snapshots WHERE id = ?1").bind(b).first<{ ref_base: number; ref_parent: string | null }>();
    expect(row).toEqual({ ref_base: 1, ref_parent: null });
  });

  it("snapshot_rows quota: a commit that would exceed the account's limit is refused with the shared error shape", async () => {
    const d = await enrollDevice("quota-dev", `quota-${randHex(4)}@example.org`);
    const pid = await newProfile(d);
    const b1 = await putBlob(d);
    const c1 = await commitSet(d, pid, "common", null, [b1]);
    expect(c1.res.status).toBe(201);
    const s1 = (await jsonOf(c1.res)).id;
    // pretend the account holds almost all of its rows already
    await env.DB.prepare("UPDATE profile_refs SET n_rows = ?1 WHERE profile_id = ?2").bind(DEFAULT_QUOTA_SNAPSHOT_ROWS, pid).run();
    const b2 = await putBlob(d);
    const c2 = await commitSet(d, pid, "common", s1, [b1, b2]); // one new row (birth of b2)
    expect(c2.res.status).toBe(429);
    expect(await jsonOf(c2.res)).toMatchObject({ error: "quota_exceeded", quota: "snapshot_rows", limit: DEFAULT_QUOTA_SNAPSHOT_ROWS, used: DEFAULT_QUOTA_SNAPSHOT_ROWS });
    // nothing was written, and the head did not move
    expect((await jsonOf(await call(`/api/profiles/${pid}/layers/common/head`, { token: d.access }))).head).toBe(s1);
    const rows = await env.DB.prepare("SELECT COUNT(*) AS n FROM snapshot_blobs WHERE snapshot_id IN (SELECT id FROM snapshots WHERE profile_id = ?1)").bind(pid).first<{ n: number }>();
    expect(rows?.n).toBe(1);
    // once there is room for the new row the same commit goes through
    await env.DB.prepare("UPDATE profile_refs SET n_rows = ?1 WHERE profile_id = ?2").bind(DEFAULT_QUOTA_SNAPSHOT_ROWS - 1, pid).run();
    const c3 = await commitSet(d, pid, "common", s1, [b1, b2]);
    expect(c3.res.status).toBe(201);
  });

  it("the cron converts, prunes and recounts; a failed commit's orphan reference rows are removed", async () => {
    const d = await enrollDevice();
    const pid = await newProfile(d);
    const b = await putBlob(d);
    const c = await commitSet(d, pid, "common", null, [b]);
    expect(c.res.status).toBe(201);
    // refs written by a commit whose snapshot row never landed, an old ULID
    const ghost = ulid(Date.now() - 2 * DAY);
    await env.DB.prepare("INSERT INTO snapshot_blobs (snapshot_id, blob_id, dead) VALUES (?1, ?2, 0)").bind(ghost, b).run();
    await env.DB.prepare("DELETE FROM gc_state WHERE name = 'orphan_refs_at'").run();
    const stats = await runCron(e());
    expect(stats.orphanRefsDeleted).toBeGreaterThanOrEqual(1);
    expect((await env.DB.prepare("SELECT COUNT(*) AS n FROM snapshot_blobs WHERE snapshot_id = ?1").bind(ghost).first<{ n: number }>())?.n).toBe(0);
    // the weekly throttle: a second run right away does not scan again
    await env.DB.prepare("INSERT INTO snapshot_blobs (snapshot_id, blob_id, dead) VALUES (?1, ?2, 0)").bind(ghost, b).run();
    expect((await runCron(e())).orphanRefsDeleted).toBe(0);
    await env.DB.prepare("DELETE FROM snapshot_blobs WHERE snapshot_id = ?1").bind(ghost).run();
  });
});
