import { STMTS_PER_BATCH } from "./limits";
import { guard, guardedBatch } from "./util";

/** The number of the last change of what is kept (backupGroups.ts); every writer of those settings raises it. */
export const REV_SQL = "COALESCE((SELECT value FROM server_settings WHERE key = 'backup_rev'), '0')";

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

/** Delete snapshots (never a head, never a base a non-revoked device reported), folding their reference rows into their ref children in the same D1 batch. */
export async function foldAndDelete(env: Env, ids: string[], rev?: string): Promise<number> {
  // with `rev`, every batch deletes only while the settings are unchanged (409 conflict_retry otherwise)
  const run = async (stmts: D1PreparedStatement[]) => {
    if (rev === undefined) await env.DB.batch(stmts);
    else await guardedBatch(env, [guard(env, `${REV_SQL} = ?1`, rev), ...stmts]);
  };
  if (ids.length === 0) return 0;
  const { results: heads } = await env.DB.prepare(
    "SELECT snapshot_id FROM layer_heads WHERE snapshot_id IN (SELECT value FROM json_each(?1))",
  )
    .bind(JSON.stringify(ids))
    .all<{ snapshot_id: string }>();
  const { results: bases } = await env.DB.prepare(
    `SELECT b.snapshot_id AS snapshot_id FROM device_bases b JOIN devices d ON d.id = b.device_id
      WHERE d.revoked_at IS NULL AND b.snapshot_id IN (SELECT value FROM json_each(?1))`,
  )
    .bind(JSON.stringify(ids))
    .all<{ snapshot_id: string }>();
  const skip = new Set([...heads, ...bases].map((h) => h.snapshot_id));
  const todo = ids.filter((i) => !skip.has(i));
  // Oldest first, and a snapshot's six statements stay in one batch (a transaction).
  let stmts: D1PreparedStatement[] = [];
  for (const id of todo) {
    const s = foldStatements(env.DB, id);
    if (stmts.length + s.length >= STMTS_PER_BATCH) {
      await run(stmts);
      stmts = [];
    }
    stmts.push(...s);
  }
  if (stmts.length) await run(stmts);
  return todo.length;
}

/** Recount the reference rows of profiles whose rows the cron changed (the per-account quota reads the counters). */
export async function recountProfiles(env: Env, profiles: Iterable<string>): Promise<void> {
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

