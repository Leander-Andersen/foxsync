import policy from "../../policy/default.json";
import { pruneDiag } from "./diag";
import { blobKey } from "./util";

const DAY = 24 * 3600 * 1000;
const GC_GRACE_MS = DAY;
const B32 = "0123456789ABCDEFGHJKMNPQRSTVWXYZ";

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
}

/** Retention: keep everything for keep_all_days, then newest snapshot per UTC day until keep_daily_days. Heads are never pruned. */
export async function pruneSnapshots(env: Env, now: number): Promise<number> {
  const keepAll = now - policy.retention.keep_all_days * DAY;
  const keepDaily = now - policy.retention.keep_daily_days * DAY;
  let total = 0;
  for (let i = 0; i < 50; i++) {
    const r = await env.DB.prepare(
      `DELETE FROM snapshots WHERE id IN (
         SELECT s.id FROM snapshots s
          WHERE s.created_at < ?1
            AND NOT EXISTS (SELECT 1 FROM layer_heads h WHERE h.snapshot_id = s.id)
            AND (s.created_at < ?2 OR EXISTS (
                 SELECT 1 FROM snapshots n
                  WHERE n.profile_id = s.profile_id AND n.layer = s.layer
                    AND n.created_at / 86400000 = s.created_at / 86400000
                    AND (n.created_at > s.created_at OR (n.created_at = s.created_at AND n.id > s.id))))
          LIMIT 500)`,
    )
      .bind(keepAll, keepDaily)
      .run();
    const n = r.meta.changes ?? 0;
    total += n;
    if (n < 500) break;
  }
  return total;
}

async function deleteOrphanRefs(env: Env, now: number): Promise<number> {
  // snapshot_blobs rows whose snapshot row never landed / was pruned. Skip the last hour (in-flight commits).
  const cut = ulidPrefixAt(now - 3600_000);
  let total = 0;
  for (let i = 0; i < 50; i++) {
    const r = await env.DB.prepare(
      `DELETE FROM snapshot_blobs WHERE snapshot_id IN (
         SELECT DISTINCT sb.snapshot_id FROM snapshot_blobs sb
          WHERE sb.snapshot_id < ?1 AND NOT EXISTS (SELECT 1 FROM snapshots s WHERE s.id = sb.snapshot_id)
          LIMIT 50)`,
    )
      .bind(cut)
      .run();
    const n = r.meta.changes ?? 0;
    total += n;
    if (n === 0) break;
  }
  return total;
}

/** Delete R2 blobs not referenced by any retained snapshot and not touched in the last 24h. */
export async function gcBlobs(env: Env, now: number): Promise<number> {
  const cutoff = now - GC_GRACE_MS;
  let total = 0;
  for (let i = 0; i < 100; i++) {
    const { results } = await env.DB.prepare(
      `DELETE FROM blobs WHERE id IN (
         SELECT b.id FROM blobs b
          WHERE b.created_at < ?1 AND b.last_seen_at < ?1
            AND NOT EXISTS (SELECT 1 FROM snapshot_blobs sb WHERE sb.blob_id = b.id)
            AND NOT EXISTS (SELECT 1 FROM snapshots s WHERE s.manifest_blob = b.id)
          LIMIT 500)
       RETURNING id`,
    )
      .bind(cutoff)
      .all<{ id: string }>();
    if (results.length === 0) break;
    await env.BLOBS.delete(results.map((r) => blobKey(r.id)));
    await env.DB.prepare("DELETE FROM blob_owners WHERE blob_id IN (SELECT value FROM json_each(?1))")
      .bind(JSON.stringify(results.map((r) => r.id)))
      .run();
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
  const snapshotsPruned = await pruneSnapshots(env, now);
  const orphanRefsDeleted = await deleteOrphanRefs(env, now);
  const blobsDeleted = await gcBlobs(env, now);
  await cleanupOwners(env);
  await pruneDiag(env, now); // TEMPORARY diagnostics retention
  console.log(JSON.stringify({ event: "cron", snapshotsPruned, orphanRefsDeleted, blobsDeleted }));
  return { snapshotsPruned, blobsDeleted, orphanRefsDeleted };
}
