// Removing a synced profile for good (DESIGN section 93): 30 days after it was deleted, or at once on "Delete now".
// The profile row goes first, in one batch with its tombstone: from then on it cannot be undone and no route shows it.
// The rest is removed in small steps that can stop anywhere and go on later.
import { gcBlobs } from "./gc";
import { profileCalls } from "./profiles";
import { recomputeAccountStmt } from "./quota";
import { HttpError, auditStmt, json, parseUlid, step, ulid } from "./util";

export const KEEP_DELETED_MS = 30 * 24 * 3600 * 1000;
/** Snapshots per step, and steps per request (or cron run). */
const CHUNK = 100;
const STEPS = 20;

/** When the 30 days of a profile deleted before this version began (migration 0022). */
const FLOOR_SQL = "COALESCE((SELECT CAST(value AS INTEGER) FROM server_settings WHERE key = 'purge_floor'), 0)";
export const DUE_AT_SQL = `MAX(deleted_at, ${FLOOR_SQL}) + ${KEEP_DELETED_MS}`;

export interface Budget {
  steps: number;
  chunk?: number;
  /** stop before a slice from this time on */
  until?: number;
  /** asked before every slice; throws when the caller's lease is gone (deleting an account) */
  alive?: () => Promise<void>;
}

/**
 * Turn a deleted profile into a tombstone, in one transaction: undo (PATCH deleted=false) either happened before, and
 * nothing is changed here, or finds no profile. `dueBy` limits it to profiles whose 30 days are over.
 */
export async function claimProfile(env: Env, pid: string, actor: string, now: number, dueBy?: number): Promise<boolean> {
  const due = dueBy === undefined ? "" : ` AND ${DUE_AT_SQL} <= ${Math.floor(dueBy)}`;
  const [ins] = await env.DB.batch([
    env.DB.prepare(
      `INSERT OR IGNORE INTO removed_profiles (id, account_id, deleted_at, removed_at, key_id)
       SELECT id, COALESCE(account_id, ''), deleted_at, ?2, key_id FROM profiles WHERE id = ?1 AND deleted_at IS NOT NULL${due}`,
    ).bind(pid, now),
    env.DB.prepare(
      `INSERT INTO audit_log (id, at, actor_email, action, target, detail)
       SELECT ?1, ?2, ?3, 'profile.purge', id, json_object('name', name, 'deleted_at', deleted_at) FROM profiles
        WHERE id = ?4 AND changes() = 1`,
    ).bind(ulid(now), now, actor, pid),
    env.DB.prepare("DELETE FROM profiles WHERE id = ?1 AND EXISTS (SELECT 1 FROM removed_profiles WHERE id = ?1)").bind(pid),
    env.DB.prepare("DELETE FROM backup_group_profiles WHERE profile_id = ?1 AND EXISTS (SELECT 1 FROM removed_profiles WHERE id = ?1)").bind(pid),
  ]);
  return (ins?.meta.changes ?? 0) === 1;
}

/**
 * Remove what a tombstoned profile left, newest snapshots first (so a snapshot's ref parent always exists). The blobs
 * go through gcBlobs with its usual rules and safety delay. False: the budget ran out; call again.
 */
export async function finishProfile(env: Env, pid: string, budget: Budget): Promise<boolean> {
  const t = await env.DB.prepare("SELECT account_id, done FROM removed_profiles WHERE id = ?1").bind(pid).first<{ account_id: string; done: number }>();
  if (!t || t.done) return true;
  await profileCalls(env, pid).forget(); // waits for a commit under way
  await env.DB.batch(
    ["layer_heads", "device_variants", "device_bases", "profile_refs"].map((tab) => env.DB.prepare(`DELETE FROM ${tab} WHERE profile_id = ?1`).bind(pid)),
  );
  const chunk = budget.chunk ?? CHUNK;
  // of an account being deleted, the files are released by its job alone: a failure there loses none of them
  const deleting = await env.DB.prepare("SELECT 1 AS x FROM accounts WHERE id = ?1 AND deleting_at IS NOT NULL").bind(t.account_id).first();
  for (;;) {
    const { results } = await env.DB.prepare("SELECT id FROM snapshots WHERE profile_id = ?1 ORDER BY id DESC LIMIT ?2").bind(pid, chunk).all<{ id: string }>();
    if (results.length === 0) break;
    if (budget.steps-- <= 0 || (budget.until !== undefined && Date.now() >= budget.until)) return false;
    await budget.alive?.();
    const ids = JSON.stringify(results.map((r) => r.id));
    const { results: blobs } = await env.DB.prepare(
      `SELECT blob_id AS id FROM snapshot_blobs WHERE snapshot_id IN (SELECT value FROM json_each(?1)) AND dead = 0
       UNION SELECT manifest_blob FROM snapshots WHERE id IN (SELECT value FROM json_each(?1))`,
    )
      .bind(ids)
      .all<{ id: string }>();
    await env.DB.batch([
      env.DB.prepare("DELETE FROM snapshot_blobs WHERE snapshot_id IN (SELECT value FROM json_each(?1))").bind(ids),
      env.DB.prepare("DELETE FROM snapshots WHERE id IN (SELECT value FROM json_each(?1))").bind(ids),
    ]);
    if (!deleting) await gcBlobs(env, Date.now(), {}, blobs.map((b) => b.id));
  }
  await env.DB.batch([env.DB.prepare("UPDATE removed_profiles SET done = 1 WHERE id = ?1").bind(pid), recomputeAccountStmt(env, t.account_id)]);
  return true;
}

/** The cron: finish what was interrupted, then remove the deleted profiles whose 30 days are over. */
export async function purgeDue(env: Env, now: number, budget: Budget = { steps: STEPS * 5 }): Promise<number> {
  const { results: due } = await env.DB.prepare(`SELECT id FROM profiles WHERE deleted_at IS NOT NULL AND ${DUE_AT_SQL} <= ?1 ORDER BY deleted_at LIMIT 100`)
    .bind(now)
    .all<{ id: string }>();
  let n = 0;
  for (const { id } of due) if (await claimProfile(env, id, "system", now, now)) n++;
  const { results: pending } = await env.DB.prepare("SELECT id FROM removed_profiles WHERE done = 0 ORDER BY removed_at LIMIT 100").all<{ id: string }>();
  for (const { id } of pending) {
    if (budget.steps <= 0) break;
    await step(`removal of profile ${id}`, () => finishProfile(env, id, budget), false);
  }
  return n;
}

/**
 * DELETE /app/api/profiles/:pid: "Delete now", for a profile that is already deleted. Answers {done:false} while there
 * is more to remove; the same call goes on with it.
 */
export async function deleteNow(env: Env, accountId: string, pid: string, actorEmail: string, budget: Budget = { steps: STEPS }): Promise<Response> {
  parseUlid(pid);
  const row = await env.DB.prepare("SELECT deleted_at FROM profiles WHERE id = ?1 AND account_id = ?2").bind(pid, accountId).first<{ deleted_at: number | null }>();
  if (row && row.deleted_at === null) throw new HttpError(409, "profile_not_deleted");
  if (row) await claimProfile(env, pid, actorEmail, Date.now());
  const mine = await env.DB.prepare("SELECT 1 AS x FROM removed_profiles WHERE id = ?1 AND account_id = ?2").bind(pid, accountId).first();
  // restored between the look and the claim
  if (!mine) throw new HttpError(row ? 409 : 404, row ? "profile_not_deleted" : "profile_not_found");
  return json({ ok: true, done: await finishProfile(env, pid, budget) });
}

/** GET /app/api/deleted-profiles: the deleted profiles of the account and when each is removed for good. */
export async function deletedWithDates(env: Env, accountId: string): Promise<Response> {
  const { results } = await env.DB.prepare(
    `SELECT id, name, deleted_at, ${DUE_AT_SQL} AS remove_at FROM profiles WHERE account_id = ?1 AND deleted_at IS NOT NULL ORDER BY deleted_at DESC LIMIT 500`,
  )
    .bind(accountId)
    .all();
  return json({ profiles: results });
}

/**
 * GET /api/profiles/deleted (device): the deleted profiles with the day each is removed, and the tombstones of removed
 * ones ("gone": nothing to restore), so that a computer that was off for months still learns that its profile was deleted.
 */
export async function deletedForDevice(env: Env, accountId: string): Promise<Response> {
  const { results } = await env.DB.prepare(
    `SELECT id, name, deleted_at, ${DUE_AT_SQL} AS remove_at, 0 AS gone FROM profiles WHERE account_id = ?1 AND deleted_at IS NOT NULL
     UNION ALL SELECT id, '', deleted_at, 0, 1 FROM removed_profiles WHERE account_id = ?1
     ORDER BY gone, deleted_at DESC LIMIT 5000`,
  )
    .bind(accountId)
    .all<{ id: string; name: string; deleted_at: number; remove_at: number; gone: number }>();
  return json({ profiles: results.map(({ gone, remove_at, ...p }) => (gone ? { ...p, gone: true } : { ...p, remove_at })) });
}
