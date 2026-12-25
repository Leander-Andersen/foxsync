// "Start over with a new key" (DESIGN section 93): the recovery key is lost and no computer has the key any more. What
// the lost key protects is deleted for good, then a computer can make a new first key.
//
// One batch begins it: from then on the profiles, snapshots and keys are gone for every route, the row in key_resets
// refuses a new first key, and key_reset_blobs lists the blobs still to be taken from the account. Everything after that
// can stop anywhere and goes on with the next request of the page or the next cron run.
import { finishBlobs, finishMarked } from "./gc";
import { finishProfile, type Budget } from "./purge";
import { recomputeAccountStmt } from "./quota";
import { HttpError, auditStmt, guard, guardedBatch, json, readJson, step } from "./util";

const STEPS = 20;
const BLOBS_PER_STEP = 500;
/** An upload of a computer that has another key of the account may still be on its way to a commit. */
const UPLOAD_MS = 3600_000;

/**
 * SQL: computer d has key k. Its wrapped copy says so, and so does what only a holder does: a vote for the key's check
 * value, or an upload to a profile of that key (a computer without a registered copy, keys from before 0.5.1).
 */
const HOLDS = `(EXISTS (SELECT 1 FROM device_keys dk WHERE dk.device_id = d.id AND dk.key_id = k.key_id)
  OR EXISTS (SELECT 1 FROM key_verifier_votes v WHERE v.key_id = k.key_id AND v.device_id = d.id)
  OR EXISTS (SELECT 1 FROM profiles p JOIN snapshots s ON s.profile_id = p.id
              WHERE p.account_id = k.account_id AND p.key_id = k.key_id AND s.device_id = d.id))`;

interface Plan {
  keys: string[];
  lost: string[];
  holders: { id: string; name: string }[];
}

async function plan(env: Env, accountId: string): Promise<Plan> {
  const [k, h] = await env.DB.batch([
    env.DB.prepare("SELECT key_id FROM account_keys WHERE account_id = ?1 ORDER BY key_id").bind(accountId),
    env.DB.prepare(
      `SELECT k.key_id AS key_id, d.id AS id, d.name AS name FROM account_keys k
         JOIN devices d ON d.account_id = k.account_id AND d.revoked_at IS NULL
        WHERE k.account_id = ?1 AND ${HOLDS} ORDER BY d.name, d.id`,
    ).bind(accountId),
  ]);
  const keys = (k!.results as { key_id: string }[]).map((r) => r.key_id);
  const rows = h!.results as { key_id: string; id: string; name: string }[];
  const held = new Set(rows.map((r) => r.key_id));
  const holders = [...new Map(rows.map((r) => [r.id, { id: r.id, name: r.name }])).values()];
  return { keys, lost: keys.filter((x) => !held.has(x)), holders };
}

const running = async (env: Env, accountId: string) =>
  (await env.DB.prepare("SELECT 1 AS x FROM key_resets WHERE account_id = ?1").bind(accountId).first()) !== null;

/** The profiles (deleted ones included) a start over removes: those of a lost key, and keyless ones when all are lost. */
const LOST_PROFILES = "account_id = ?1 AND (key_id IN (SELECT value FROM json_each(?2)) OR (?3 = 1 AND key_id IS NULL))";

/** GET /app/api/start-over: whether it is offered, who still has a key, and what would be deleted. */
export async function startOverStatus(env: Env, accountId: string): Promise<Response> {
  const p = await plan(env, accountId);
  const full = p.lost.length === p.keys.length;
  const { results } = await env.DB.prepare(`SELECT name, ${LOST_PROFILES} AS lost FROM profiles WHERE account_id = ?1 ORDER BY name LIMIT 1000`)
    .bind(accountId, JSON.stringify(p.lost), full ? 1 : 0)
    .all<{ name: string; lost: number }>();
  const acc = await env.DB.prepare("SELECT name FROM accounts WHERE id = ?1").bind(accountId).first<{ name: string }>();
  return json({
    running: await running(env, accountId),
    account_name: acc?.name ?? "",
    has_key: p.keys.length > 0,
    can_start: p.lost.length > 0,
    holders: p.holders,
    deletes: p.lost.length > 0 ? results.filter((r) => r.lost).map((r) => r.name) : [],
    keeps: results.filter((r) => !r.lost).map((r) => r.name),
  });
}

/** The one batch that starts it. */
export async function beginStartOver(env: Env, accountId: string, actorEmail: string): Promise<void> {
  if (await running(env, accountId)) return;
  const p = await plan(env, accountId);
  if (p.keys.length === 0) throw new HttpError(409, "nothing_to_start_over");
  if (p.lost.length === 0) throw new HttpError(409, "key_not_lost", { computers: p.holders.map((h) => h.name) });
  const full = p.lost.length === p.keys.length ? 1 : 0;
  const lost = JSON.stringify(p.lost);
  const now = Date.now();
  const lostSnaps = `snapshots s JOIN profiles p ON p.id = s.profile_id WHERE p.account_id = ?1 AND p.key_id IN (SELECT value FROM json_each(?2))`;
  const count = await env.DB.prepare(`SELECT COUNT(*) AS n FROM profiles WHERE ${LOST_PROFILES}`).bind(accountId, lost, full).first<{ n: number }>();
  const inLost = "key_id IN (SELECT value FROM json_each(?2))";
  await guardedBatch(env, [
    // still nobody has a lost key, and no key was added since the look above
    guard(
      env,
      `(SELECT COUNT(*) FROM account_keys WHERE account_id = ?1) = ?3 AND NOT EXISTS (SELECT 1 FROM key_resets WHERE account_id = ?1)
       AND NOT EXISTS (SELECT 1 FROM account_keys k JOIN devices d ON d.account_id = k.account_id AND d.revoked_at IS NULL
                        WHERE k.account_id = ?1 AND k.key_id IN (SELECT value FROM json_each(?2)) AND ${HOLDS})`,
      accountId,
      lost,
      p.keys.length,
    ),
    env.DB.prepare("INSERT INTO key_resets (account_id, started_at, actor, full) VALUES (?1, ?2, ?3, ?4)").bind(accountId, now, actorEmail, full),
    full
      ? env.DB.prepare("INSERT OR IGNORE INTO key_reset_blobs (account_id, blob_id) SELECT account_id, blob_id FROM blob_owners WHERE account_id = ?1").bind(accountId)
      : // what the removed snapshots name, and old blobs nothing names
        env.DB.prepare(
          `INSERT OR IGNORE INTO key_reset_blobs (account_id, blob_id)
           SELECT o.account_id, o.blob_id FROM blob_owners o WHERE o.account_id = ?1 AND (
             o.blob_id IN (SELECT sb.blob_id FROM snapshot_blobs sb WHERE sb.dead = 0 AND sb.snapshot_id IN (SELECT s.id FROM ${lostSnaps}))
             OR o.blob_id IN (SELECT s.manifest_blob FROM ${lostSnaps})
             OR (o.blob_id IN (SELECT id FROM blobs WHERE last_seen_at < ?3)
                 AND NOT EXISTS (SELECT 1 FROM snapshot_blobs sb WHERE sb.blob_id = o.blob_id AND sb.dead = 0)
                 AND NOT EXISTS (SELECT 1 FROM snapshots s WHERE s.manifest_blob = o.blob_id)))`,
        ).bind(accountId, lost, now - UPLOAD_MS),
    env.DB.prepare(
      `INSERT OR IGNORE INTO removed_profiles (id, account_id, deleted_at, removed_at)
       SELECT id, account_id, COALESCE(deleted_at, ?4), ?4 FROM profiles WHERE ${LOST_PROFILES}`,
    ).bind(accountId, lost, full, now),
    env.DB.prepare(`DELETE FROM profiles WHERE ${LOST_PROFILES}`).bind(accountId, lost, full),
    env.DB.prepare(`DELETE FROM device_keys WHERE key_id IN (SELECT value FROM json_each(?1))`).bind(lost),
    env.DB.prepare(`DELETE FROM key_verifier_votes WHERE key_id IN (SELECT value FROM json_each(?1))`).bind(lost),
    env.DB.prepare(
      `DELETE FROM key_endorsements WHERE account_id = ?1 AND (${inLost} OR endorsed_by IN (SELECT value FROM json_each(?2)))`,
    ).bind(accountId, lost),
    env.DB.prepare(`DELETE FROM account_keys WHERE account_id = ?1 AND ${inLost}`).bind(accountId, lost),
    // a lost primary key: another key that a computer has takes its place; none left = the account has no key
    env.DB.prepare(
      `UPDATE accounts SET primary_key_id =
         (SELECT k.key_id FROM account_keys k WHERE k.account_id = ?1 ORDER BY k.created_at DESC, k.key_id LIMIT 1)
        WHERE id = ?1 AND NOT EXISTS (SELECT 1 FROM account_keys k WHERE k.account_id = ?1 AND k.key_id = accounts.primary_key_id)`,
    ).bind(accountId),
    auditStmt(env, actorEmail, "account.start_over", accountId, { keys: p.lost.length, profiles: count?.n ?? 0, kept_keys: p.keys.length - p.lost.length }),
  ]);
}

/**
 * Take up to BLOBS_PER_STEP listed blobs from the account: its ownership goes unless a snapshot it keeps names them, and
 * what nobody else owns or names is deleted at once, marked first as gcBlobs does, so no upload can come to depend on it.
 */
async function releaseBlobs(env: Env, accountId: string, ids: string[]): Promise<void> {
  const list = JSON.stringify(ids);
  // some snapshot (of the profiles `join` allows) names the blob in `col`
  const named = (col: string, join = "") =>
    `(EXISTS (SELECT 1 FROM snapshot_blobs sb JOIN snapshots s ON s.id = sb.snapshot_id ${join} WHERE sb.blob_id = ${col} AND sb.dead = 0)
      OR EXISTS (SELECT 1 FROM snapshots s ${join} WHERE s.manifest_blob = ${col}))`;
  const mine = named("blob_owners.blob_id", "JOIN profiles p ON p.id = s.profile_id AND p.account_id = ?1");
  const [, marked] = await env.DB.batch([
    env.DB.prepare(`DELETE FROM blob_owners WHERE account_id = ?1 AND blob_id IN (SELECT value FROM json_each(?2)) AND NOT ${mine}`).bind(accountId, list),
    env.DB.prepare(
      `UPDATE blobs SET deleting = 1 WHERE deleting = 0 AND id IN (SELECT value FROM json_each(?1))
         AND NOT EXISTS (SELECT 1 FROM blob_owners o WHERE o.blob_id = blobs.id) AND NOT ${named("blobs.id")} RETURNING id`,
    ).bind(list),
    env.DB.prepare("DELETE FROM key_reset_blobs WHERE account_id = ?1 AND blob_id IN (SELECT value FROM json_each(?2))").bind(accountId, list),
  ]);
  await finishBlobs(env, ((marked?.results ?? []) as { id: string }[]).map((r) => r.id));
}

/** One bounded round of a start over. True: it is over (or there is none). */
export async function advanceStartOver(env: Env, accountId: string, budget: Budget & { blobs?: number } = { steps: STEPS }): Promise<boolean> {
  const reset = await env.DB.prepare("SELECT full FROM key_resets WHERE account_id = ?1").bind(accountId).first<{ full: number }>();
  if (!reset) return true;
  // 1. the snapshot rows of the removed profiles, so that they name no blob any more
  const { results: pending } = await env.DB.prepare("SELECT id FROM removed_profiles WHERE account_id = ?1 AND done = 0").bind(accountId).all<{ id: string }>();
  for (const { id } of pending) if (!(await finishProfile(env, id, budget))) return false;
  // 2. the blobs
  for (;;) {
    const { results } = await env.DB.prepare("SELECT blob_id AS id FROM key_reset_blobs WHERE account_id = ?1 LIMIT ?2")
      .bind(accountId, budget.blobs ?? BLOBS_PER_STEP)
      .all<{ id: string }>();
    if (results.length === 0) {
      if (!reset.full) break;
      // uploaded while this ran: listed like the others
      const more = await env.DB.prepare("INSERT OR IGNORE INTO key_reset_blobs (account_id, blob_id) SELECT account_id, blob_id FROM blob_owners WHERE account_id = ?1")
        .bind(accountId)
        .run();
      if ((more.meta.changes ?? 0) === 0) break;
      continue;
    }
    if (budget.steps-- <= 0) return false;
    await releaseBlobs(env, accountId, results.map((r) => r.id));
  }
  // 3. R2 objects an interrupted round marked, then a new key is accepted again
  await finishMarked(env);
  await guardedBatch(env, [
    guard(
      env,
      `NOT EXISTS (SELECT 1 FROM removed_profiles WHERE account_id = ?1 AND done = 0)
       AND NOT EXISTS (SELECT 1 FROM key_reset_blobs WHERE account_id = ?1)
       AND (?2 = 0 OR NOT EXISTS (SELECT 1 FROM blob_owners WHERE account_id = ?1))`,
      accountId,
      reset.full,
    ),
    env.DB.prepare("DELETE FROM key_resets WHERE account_id = ?1").bind(accountId),
    recomputeAccountStmt(env, accountId),
  ]);
  return true;
}

/**
 * POST /app/api/start-over {account_name}: start it, or go on with the one under way (no name needed then). Signed-in
 * person only, for their own account. {running:true} = call again.
 */
export async function startOver(req: Request, env: Env, accountId: string, actorEmail: string, budget?: Budget): Promise<Response> {
  const body = await readJson(req, 1024);
  if (!(await running(env, accountId))) {
    const acc = await env.DB.prepare("SELECT name FROM accounts WHERE id = ?1").bind(accountId).first<{ name: string }>();
    if (typeof body.account_name !== "string" || !acc || body.account_name.trim() !== acc.name.trim()) throw new HttpError(400, "name_mismatch");
    await beginStartOver(env, accountId, actorEmail);
  }
  return json({ ok: true, running: !(await advanceStartOver(env, accountId, budget)) });
}

/** The cron: go on with start overs whose page was closed. */
export async function resumeStartOvers(env: Env): Promise<void> {
  const { results } = await env.DB.prepare("SELECT account_id FROM key_resets ORDER BY started_at LIMIT 20").all<{ account_id: string }>();
  for (const { account_id } of results) await step(`start over of account ${account_id}`, () => advanceStartOver(env, account_id), false);
}
