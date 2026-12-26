import { pruneOldReleases } from "./agent";
import { foldAndDelete, recountProfiles } from "./fold";
import { pruneSnapshots } from "./prune";
import { purgeDue } from "./purge";
import { resumeStartOvers } from "./startover";
import { STMTS_PER_BATCH } from "./limits";
import { blobKey, step, ulid } from "./util";

export { foldAndDelete, pruneSnapshots };

const DAY = 24 * 3600 * 1000;
const GC_GRACE_MS = DAY;
const B32 = "0123456789ABCDEFGHJKMNPQRSTVWXYZ";
const ORPHAN_REFS_EVERY_MS = 7 * DAY;
const CONVERT_BATCH = 50;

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

/** Test seam: runs after the D1 batch of one gcBlobs round and before its R2 delete (where the old races lived). */
export interface GcHooks {
  afterD1Delete?: () => Promise<void>;
  /** after the R2 delete, before the blobs rows are removed */
  afterR2Delete?: () => Promise<void>;
}

/** How long one finisher owns a mark. Far longer than the one R2 call it is for. */
export const FINISH_LEASE_MS = 15 * 60_000;

/**
 * Steps 2 and 3 of gcBlobs for blobs marked `deleting`: the R2 objects, then their rows. Safe to repeat.
 * Only one finisher at a time: each takes the mark in D1 first and deletes only what it got. Without that, a second one
 * could delete the object again after the first removed the row and the same bytes were uploaded anew.
 */
export async function finishBlobs(env: Env, ids: string[], hooks: GcHooks = {}): Promise<void> {
  if (ids.length === 0) return;
  const run = ulid();
  const now = Date.now();
  const taken = await env.DB.prepare(
    `UPDATE blobs SET finisher = ?1, finish_until = ?2 WHERE deleting = 1 AND size > 0 AND id IN (SELECT value FROM json_each(?3))
       AND (finisher IS NULL OR finish_until < ?4) RETURNING id`,
  )
    .bind(run, now + FINISH_LEASE_MS, JSON.stringify(ids), now)
    .all<{ id: string }>();
  const mine = taken.results.map((r) => r.id);
  if (mine.length === 0) return;
  await env.BLOBS.delete(mine.map((id) => blobKey(id)));
  if (hooks.afterR2Delete) await hooks.afterR2Delete();
  await env.DB.prepare("DELETE FROM blobs WHERE deleting = 1 AND finisher = ?1 AND id IN (SELECT value FROM json_each(?2))").bind(run, JSON.stringify(mine)).run();
}

/** Finish every mark an interrupted run left. Returns how many. */
export async function finishMarked(env: Env, hooks: GcHooks = {}): Promise<number> {
  let total = 0;
  for (let i = 0; i < 100; i++) {
    const { results } = await env.DB.prepare("SELECT id FROM blobs WHERE deleting = 1 AND size > 0 AND (finisher IS NULL OR finish_until < ?1) LIMIT 500")
      .bind(Date.now())
      .all<{ id: string }>();
    if (results.length === 0) break;
    await finishBlobs(env, results.map((r) => r.id), hooks);
    total += results.length;
  }
  return total;
}

// A blob is dead when nothing retained references it and nobody touched it for a day. One definition, used by both
// statements of the marking batch, so they agree inside the batch's transaction.
const DEAD_BLOB = `b.deleting = 0 AND b.created_at < ?1 AND b.last_seen_at < ?1
   AND NOT EXISTS (SELECT 1 FROM snapshot_blobs sb WHERE sb.blob_id = b.id AND sb.dead = 0)
   AND NOT EXISTS (SELECT 1 FROM snapshots s WHERE s.manifest_blob = b.id)`;

/**
 * Delete R2 blobs not referenced by any retained snapshot and not touched in the last 24h (WS-11).
 *
 * Three steps, each safe to repeat and to stop after:
 *  1. ONE D1 batch deletes the ownership rows and marks the blobs row `deleting = 1`. From then on check and commit see
 *     the blob as not owned, and blobPut answers 503 for the id (it cannot start owning it again), so nothing can come
 *     to depend on the object.
 *  2. The R2 objects are deleted.
 *  3. Only then the blobs rows still marked `deleting` are removed. A crash between the steps leaves rows marked
 *     `deleting`: the next run finishes them first.
 */
export async function gcBlobs(env: Env, now: number, hooks: GcHooks = {}, only?: string[]): Promise<number> {
  const cutoff = now - GC_GRACE_MS;
  // leftovers of an earlier run that stopped between the steps
  let total = only ? 0 : await finishMarked(env, hooks);
  const finish = (ids: string[]) => finishBlobs(env, ids, hooks);
  // `only` (a removed profile's blobs, DESIGN section 93): the same rules, looked at 500 of those ids at a time
  let from = 0;
  for (let i = 0; only ? from < only.length : i < 100; i++) {
    const { results: cand } = only
      ? await env.DB.prepare(`SELECT b.id AS id FROM blobs b WHERE b.id IN (SELECT value FROM json_each(?2)) AND ${DEAD_BLOB}`)
          .bind(cutoff, JSON.stringify(only.slice(from, (from += 500))))
          .all<{ id: string }>()
      : await env.DB.prepare(`SELECT b.id AS id FROM blobs b WHERE ${DEAD_BLOB} ORDER BY b.id LIMIT 500`)
          .bind(cutoff)
          .all<{ id: string }>();
    if (cand.length === 0) {
      if (only) continue;
      break;
    }
    const ids = JSON.stringify(cand.map((r) => r.id));
    const [, marked] = await env.DB.batch([
      env.DB.prepare(
        `DELETE FROM blob_owners WHERE blob_id IN (SELECT b.id FROM blobs b WHERE b.id IN (SELECT value FROM json_each(?2)) AND ${DEAD_BLOB})`,
      ).bind(cutoff, ids),
      env.DB.prepare(
        `UPDATE blobs SET deleting = 1 WHERE id IN (SELECT b.id FROM blobs b WHERE b.id IN (SELECT value FROM json_each(?2)) AND ${DEAD_BLOB})
         RETURNING id`,
      ).bind(cutoff, ids),
    ]);
    const gone = ((marked?.results ?? []) as { id: string }[]).map((r) => r.id);
    if (hooks.afterD1Delete) await hooks.afterD1Delete();
    await finish(gone);
    // QUOTA HOOK: used_bytes -= size (the blob_owners rows deleted above named the accounts)
    total += gone.length;
    if (!only && (gone.length === 0 || cand.length < 500)) break; // nothing changed (candidates touched meanwhile) or last page
  }
  return total;
}

/** Ownership rows whose blob is gone or whose account no longer exists (merged away). Skips fresh rows' blobs via the join. */
export async function cleanupOwners(env: Env): Promise<void> {
  await env.DB.batch([
    env.DB.prepare("DELETE FROM blob_owners WHERE blob_id NOT IN (SELECT id FROM blobs)"),
    env.DB.prepare("DELETE FROM blob_owners WHERE account_id NOT IN (SELECT id FROM accounts)"),
    env.DB.prepare("DELETE FROM account_retention WHERE account_id NOT IN (SELECT id FROM accounts)"),
    env.DB.prepare("DELETE FROM usage_daily WHERE account_id NOT IN (SELECT id FROM accounts)"),
    env.DB.prepare("DELETE FROM removed_profiles WHERE account_id NOT IN (SELECT id FROM accounts)"),
    env.DB.prepare("DELETE FROM key_resets WHERE account_id NOT IN (SELECT id FROM accounts)"),
    env.DB.prepare("DELETE FROM key_reset_blobs WHERE account_id NOT IN (SELECT id FROM accounts)"),
    env.DB.prepare("DELETE FROM key_signs WHERE key_id NOT IN (SELECT key_id FROM account_keys)"),
  ]);
}

export async function cleanupAuth(env: Env, now: number): Promise<void> {
  await env.DB.batch([
    env.DB.prepare("DELETE FROM access_tokens WHERE expires_at <= ?1").bind(now),
    env.DB.prepare("DELETE FROM refresh_tokens WHERE expires_at <= ?1").bind(now),
    env.DB.prepare("DELETE FROM enrollments WHERE expires_at <= ?1").bind(now - DAY),
  ]);
}

/** The daily jobs. Each stands alone and is safe to repeat, so a failing one does not hold back the rest (a count of 0 then). */
export async function runCron(env: Env, now = Date.now()): Promise<GcStats> {
  await step("cleanupAuth", () => cleanupAuth(env, now), undefined);
  const snapshotsConverted = await step("convertLegacySnapshots", () => convertLegacySnapshots(env), 0);
  // start overs and removals that were interrupted, then the profiles deleted 30 days ago (DESIGN section 93)
  await step("resumeStartOvers", () => resumeStartOvers(env), undefined);
  await step("purgeDeleted", () => purgeDue(env, now), 0);
  const snapshotsPruned = await step("pruneSnapshots", () => pruneSnapshots(env, now), 0);
  const orphanRefsDeleted = await step("deleteOrphanRefs", () => deleteOrphanRefs(env, now), 0);
  await step("backfillProfileRefs", () => backfillProfileRefs(env), undefined);
  const blobsDeleted = await step("gcBlobs", () => gcBlobs(env, now), 0);
  await step("cleanupOwners", () => cleanupOwners(env), undefined);
  const oldReleaseFiles = await step("pruneOldReleases", () => pruneOldReleases(env, now), 0);
  console.log(JSON.stringify({ event: "cron", snapshotsConverted, snapshotsPruned, orphanRefsDeleted, blobsDeleted, oldReleaseFiles }));
  return { snapshotsPruned, blobsDeleted, orphanRefsDeleted, snapshotsConverted };
}
