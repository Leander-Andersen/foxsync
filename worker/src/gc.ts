import policy from "../../policy/default.json";
import { pruneOldReleases } from "./agent";
import { pruneDiag } from "./diag";
import { blobKey } from "./util";

const DAY = 24 * 3600 * 1000;
const GC_GRACE_MS = DAY;
const B32 = "0123456789ABCDEFGHJKMNPQRSTVWXYZ";
const ORPHAN_REFS_EVERY_MS = 7 * DAY;
const PRUNE_BATCH = 100;
const CONVERT_BATCH = 50;
const STMTS_PER_BATCH = 40;

function ulidPrefixAt(ms: number): string {
  let t = ms;
  let ts = "";
  for (let i = 0; i < 10; i++) {
    ts = B32[t % 32]! + ts;
    t = Math.floor(t / 32);
  }
  return ts; // compare as string prefix against ULIDs
}

export interface GcStats {
  snapshotsPruned: number;
  blobsDeleted: number;
  orphanRefsDeleted: number;
  snapshotsConverted: number;
}

/*
 * Snapshot references (DESIGN section 33). snapshot_blobs holds reference events, not full sets:
 *   dead = 0 "birth": the blob is in the snapshot and not in its ref parent's set
 *   dead = 1 "death": the blob is in the ref parent's set and not in the snapshot
 * snapshots.ref_base = 1 means the births are the complete set (legacy rows, chain walks stop);
 * ref_base = 0 means set(S) = set(ref_parent(S)) + births - deaths. ref_parent is NULL or names an existing snapshot.
 *
 * Invariants kept here:
 *  - pruning a snapshot P folds P's events into each snapshot that has P as ref parent (the child's own
 *    event on the same blob wins) and re-points the child, so the set of every remaining snapshot is unchanged;
 *  - a blob is referenced iff some birth row names it: such a row sits on an existing snapshot, which contains the blob.
 */

/** Statements that remove snapshot `id` (?1) from the reference graph without changing any other snapshot's set. */
function foldStatements(db: D1Database, id: string): D1PreparedStatement[] {
  const baseOfP = "(SELECT ref_base FROM snapshots WHERE id = ?1)";
  const parentOfP = "(SELECT ref_parent FROM snapshots WHERE id = ?1)";
  return [
    // P is a delta: move its events to the children. INSERT OR IGNORE: a child's own event on a blob wins.
    // Deaths are pointless when P has no ref parent (nothing above to remove the blob from).
    db
      .prepare(
        `INSERT OR IGNORE INTO snapshot_blobs (snapshot_id, blob_id, dead)
         SELECT c.id, e.blob_id, e.dead FROM snapshots c JOIN snapshot_blobs e ON e.snapshot_id = ?1
          WHERE c.ref_parent = ?1 AND ${baseOfP} = 0 AND (e.dead = 0 OR ${parentOfP} IS NOT NULL)`,
      )
      .bind(id),
    // P is a base (full set): its children become bases holding P's set with their own events applied.
    db
      .prepare(
        `INSERT OR IGNORE INTO snapshot_blobs (snapshot_id, blob_id, dead)
         SELECT c.id, e.blob_id, 0 FROM snapshots c JOIN snapshot_blobs e ON e.snapshot_id = ?1
          WHERE c.ref_parent = ?1 AND e.dead = 0 AND ${baseOfP} = 1`,
      )
      .bind(id),
    db
      .prepare(
        `DELETE FROM snapshot_blobs WHERE dead = 1 AND ${baseOfP} = 1
            AND snapshot_id IN (SELECT id FROM snapshots WHERE ref_parent = ?1)`,
      )
      .bind(id),
    db
      .prepare(
        `UPDATE snapshots SET
           ref_base = (SELECT p.ref_base FROM snapshots p WHERE p.id = ?1),
           ref_parent = (SELECT CASE WHEN p.ref_base = 1 THEN NULL ELSE p.ref_parent END FROM snapshots p WHERE p.id = ?1)
          WHERE ref_parent = ?1 AND EXISTS (SELECT 1 FROM snapshots WHERE id = ?1)`,
      )
      .bind(id),
    db.prepare("DELETE FROM snapshot_blobs WHERE snapshot_id = ?1").bind(id),
    db.prepare("DELETE FROM snapshots WHERE id = ?1").bind(id),
  ];
}

/** Delete snapshots (never a head), folding their reference rows into their ref children in the same D1 batch. */
export async function foldAndDelete(env: Env, ids: string[]): Promise<number> {
  if (ids.length === 0) return 0;
  const { results: heads } = await env.DB.prepare(
    "SELECT snapshot_id FROM layer_heads WHERE snapshot_id IN (SELECT value FROM json_each(?1))",
  )
    .bind(JSON.stringify(ids))
    .all<{ snapshot_id: string }>();
  const skip = new Set(heads.map((h) => h.snapshot_id));
  const todo = ids.filter((i) => !skip.has(i));
  // Oldest first, and a snapshot's six statements stay in one batch (a transaction).
  let stmts: D1PreparedStatement[] = [];
  for (const id of todo) {
    const s = foldStatements(env.DB, id);
    if (stmts.length + s.length > STMTS_PER_BATCH) {
      await env.DB.batch(stmts);
      stmts = [];
    }
    stmts.push(...s);
  }
  if (stmts.length) await env.DB.batch(stmts);
  return todo.length;
}

/** Recount the reference rows of profiles whose rows the cron changed (the per-account quota reads the counters). */
async function recountProfiles(env: Env, profiles: Iterable<string>): Promise<void> {
  const stmts = [...profiles].map((p) =>
    env.DB
      .prepare(
        `INSERT OR REPLACE INTO profile_refs (profile_id, n_rows)
         SELECT ?1, COUNT(*) FROM snapshot_blobs WHERE snapshot_id IN (SELECT id FROM snapshots WHERE profile_id = ?1)`,
      )
      .bind(p),
  );
  for (let i = 0; i < stmts.length; i += STMTS_PER_BATCH) await env.DB.batch(stmts.slice(i, i + STMTS_PER_BATCH));
}

/**
 * Retention: keep everything for keep_all_days, then newest snapshot per UTC day until keep_daily_days. Heads are never
 * pruned. Reference rows are folded into the surviving children in the same batch as the delete.
 */
export async function pruneSnapshots(env: Env, now: number): Promise<number> {
  const keepAll = now - policy.retention.keep_all_days * DAY;
  const keepDaily = now - policy.retention.keep_daily_days * DAY;
  let total = 0;
  const touched = new Set<string>();
  for (let i = 0; i < 50; i++) {
    // The day test is a created_at range on the (profile_id, layer, created_at) index, not a division per row.
    const { results } = await env.DB.prepare(
      `SELECT s.id AS id, s.profile_id AS profile_id FROM snapshots s
        WHERE s.created_at < ?1
          AND NOT EXISTS (SELECT 1 FROM layer_heads h WHERE h.snapshot_id = s.id)
          AND (s.created_at < ?2 OR EXISTS (
               SELECT 1 FROM snapshots n
                WHERE n.profile_id = s.profile_id AND n.layer = s.layer
                  AND n.created_at >= (s.created_at / 86400000) * 86400000
                  AND n.created_at < (s.created_at / 86400000) * 86400000 + 86400000
                  AND (n.created_at > s.created_at OR (n.created_at = s.created_at AND n.id > s.id))))
        ORDER BY s.created_at, s.id
        LIMIT ${PRUNE_BATCH}`,
    )
      .bind(keepAll, keepDaily)
      .all<{ id: string; profile_id: string }>();
    if (results.length === 0) break;
    const n = await foldAndDelete(env, results.map((r) => r.id));
    for (const r of results) touched.add(r.profile_id);
    total += n;
    if (n === 0 || results.length < PRUNE_BATCH) break;
  }
  await recountProfiles(env, touched);
  return total;
}

/**
 * Convert legacy full-set snapshots to deltas, newest first, in small batches (the migration itself touches no rows).
 * A snapshot S is converted against its parent P while P is still a full set: births that P already has are dropped,
 * P's blobs missing from S become deaths. Both statements are guarded, so a repeated or interleaved run changes nothing.
 */
export async function convertLegacySnapshots(env: Env, maxBatches = 20): Promise<number> {
  let total = 0;
  const touched = new Set<string>();
  for (let i = 0; i < maxBatches; i++) {
    const { results } = await env.DB.prepare(
      `SELECT s.id AS id, s.parent_id AS parent_id, s.profile_id AS profile_id
         FROM snapshots s JOIN snapshots p ON p.id = s.parent_id
        WHERE s.ref_base = 1 AND p.ref_base = 1 AND p.profile_id = s.profile_id AND p.layer = s.layer
        ORDER BY s.created_at DESC LIMIT ${CONVERT_BATCH}`,
    ).all<{ id: string; parent_id: string; profile_id: string }>();
    if (results.length === 0) break;
    const both = "(SELECT ref_base FROM snapshots WHERE id = ?1) = 1 AND (SELECT ref_base FROM snapshots WHERE id = ?2) = 1";
    let stmts: D1PreparedStatement[] = [];
    for (const r of results) {
      const s = [
        env.DB
          .prepare(
            `INSERT INTO snapshot_blobs (snapshot_id, blob_id, dead)
             SELECT ?1, p.blob_id, 1 FROM snapshot_blobs p
              WHERE p.snapshot_id = ?2 AND p.dead = 0 AND ${both}
                AND NOT EXISTS (SELECT 1 FROM snapshot_blobs x WHERE x.snapshot_id = ?1 AND x.blob_id = p.blob_id)`,
          )
          .bind(r.id, r.parent_id),
        env.DB
          .prepare(
            `DELETE FROM snapshot_blobs WHERE snapshot_id = ?1 AND dead = 0 AND ${both}
                AND blob_id IN (SELECT blob_id FROM snapshot_blobs WHERE snapshot_id = ?2 AND dead = 0)`,
          )
          .bind(r.id, r.parent_id),
        env.DB
          .prepare(`UPDATE snapshots SET ref_base = 0, ref_parent = ?2 WHERE id = ?1 AND ${both}`)
          .bind(r.id, r.parent_id),
      ];
      if (stmts.length + s.length > STMTS_PER_BATCH) {
        await env.DB.batch(stmts);
        stmts = [];
      }
      stmts.push(...s);
      touched.add(r.profile_id);
    }
    if (stmts.length) await env.DB.batch(stmts);
    total += results.length;
    if (results.length < CONVERT_BATCH) break;
  }
  await recountProfiles(env, touched);
  return total;
}

/** Profiles that have reference rows but no counter yet (never committed since the migration). */
async function backfillProfileRefs(env: Env): Promise<void> {
  await env.DB.prepare(
    `INSERT OR IGNORE INTO profile_refs (profile_id, n_rows)
     SELECT p.id, (SELECT COUNT(*) FROM snapshot_blobs WHERE snapshot_id IN (SELECT id FROM snapshots WHERE profile_id = p.id))
       FROM profiles p WHERE NOT EXISTS (SELECT 1 FROM profile_refs r WHERE r.profile_id = p.id) LIMIT 20`,
  ).run();
}

/**
 * Reference rows whose snapshot row never landed (a commit that failed after writing its refs). Old enough to
 * rule out in-flight commits. They only appear after failed commits, so this full scan runs about weekly, not daily.
 */
async function deleteOrphanRefs(env: Env, now: number): Promise<number> {
  const last = await env.DB.prepare("SELECT value FROM gc_state WHERE name = 'orphan_refs_at'").first<{ value: number }>();
  if (last && now - last.value < ORPHAN_REFS_EVERY_MS) return 0;
  const cut = ulidPrefixAt(now - 3600_000);
  let total = 0;
  for (let i = 0; i < 20; i++) {
    const { results } = await env.DB.prepare(
      `SELECT DISTINCT sb.snapshot_id AS id FROM snapshot_blobs sb LEFT JOIN snapshots s ON s.id = sb.snapshot_id
        WHERE s.id IS NULL AND sb.snapshot_id < ?1 LIMIT 100`,
    )
      .bind(cut)
      .all<{ id: string }>();
    if (results.length === 0) break;
    const r = await env.DB.prepare("DELETE FROM snapshot_blobs WHERE snapshot_id IN (SELECT value FROM json_each(?1))")
      .bind(JSON.stringify(results.map((x) => x.id)))
      .run();
    total += r.meta.changes ?? 0;
  }
  await env.DB.prepare("INSERT OR REPLACE INTO gc_state (name, value) VALUES ('orphan_refs_at', ?1)").bind(now).run();
  return total;
}

/** Delete R2 blobs not referenced by any retained snapshot and not touched in the last 24h. */
export async function gcBlobs(env: Env, now: number): Promise<number> {
  const cutoff = now - GC_GRACE_MS;
  let total = 0;
  for (let i = 0; i < 100; i++) {
    // "referenced" = some birth row names the blob (see the invariants above); uses snapshot_blobs_live
    const { results } = await env.DB.prepare(
      `DELETE FROM blobs WHERE id IN (
         SELECT b.id FROM blobs b
          WHERE b.created_at < ?1 AND b.last_seen_at < ?1
            AND NOT EXISTS (SELECT 1 FROM snapshot_blobs sb WHERE sb.blob_id = b.id AND sb.dead = 0)
            AND NOT EXISTS (SELECT 1 FROM snapshots s WHERE s.manifest_blob = b.id)
          LIMIT 500)
       RETURNING id, size`,
    )
      .bind(cutoff)
      .all<{ id: string; size: number }>();
    if (results.length === 0) break;
    await env.BLOBS.delete(results.map((r) => blobKey(r.id)));
    await env.DB.prepare("DELETE FROM blob_owners WHERE blob_id IN (SELECT value FROM json_each(?1))")
      .bind(JSON.stringify(results.map((r) => r.id)))
      .run();
    // QUOTA HOOK: used_bytes -= size  (per owning account: the blob_owners rows deleted just above name them;
    // `size` of each deleted blob is in `results`)
    total += results.length;
    if (results.length < 500) break;
  }
  return total;
}

/** Ownership rows whose blob is gone or whose account no longer exists (merged away). Skips fresh rows' blobs via the join. */
export async function cleanupOwners(env: Env): Promise<void> {
  await env.DB.batch([
    env.DB.prepare("DELETE FROM blob_owners WHERE blob_id NOT IN (SELECT id FROM blobs)"),
    env.DB.prepare("DELETE FROM blob_owners WHERE account_id NOT IN (SELECT id FROM accounts)"),
  ]);
}

export async function cleanupAuth(env: Env, now: number): Promise<void> {
  await env.DB.batch([
    env.DB.prepare("DELETE FROM access_tokens WHERE expires_at <= ?1").bind(now),
    env.DB.prepare("DELETE FROM refresh_tokens WHERE expires_at <= ?1").bind(now),
    env.DB.prepare("DELETE FROM enrollments WHERE expires_at <= ?1").bind(now - DAY),
  ]);
}

export async function runCron(env: Env, now = Date.now()): Promise<GcStats> {
  await cleanupAuth(env, now);
  const snapshotsConverted = await convertLegacySnapshots(env);
  const snapshotsPruned = await pruneSnapshots(env, now);
  const orphanRefsDeleted = await deleteOrphanRefs(env, now);
  await backfillProfileRefs(env);
  const blobsDeleted = await gcBlobs(env, now);
  await cleanupOwners(env);
  await pruneDiag(env, now); // TEMPORARY diagnostics retention
  const oldReleaseFiles = await pruneOldReleases(env, now);
  console.log(JSON.stringify({ event: "cron", snapshotsConverted, snapshotsPruned, orphanRefsDeleted, blobsDeleted, oldReleaseFiles }));
  return { snapshotsPruned, blobsDeleted, orphanRefsDeleted, snapshotsConverted };
}
