// "Start over with a new key" (DESIGN section 93): the recovery key is lost and no computer has the key any more. What
// the lost key protects is deleted for good, then a computer can make a new first key.
//
// When in doubt it refuses: any sign that a connected computer used the key blocks it, so does a connected computer whose
// program has not said which keys it holds, and every one without a sign must be confirmed by the person.
//
// One batch begins it: from then on the profiles, snapshots and keys are gone for every route, the row in key_resets
// refuses a new first key, and key_reset_blobs lists the blobs still to be taken from the account. Everything after that
// can stop anywhere and goes on with the next request of the page or the next cron run.
import { finishBlobs } from "./gc";
import { finishProfile, type Budget } from "./purge";
import { recomputeAccountStmt } from "./quota";
import { HttpError, ULID_RE, auditStmt, guard, guardedBatch, json, readJson, step } from "./util";

const STEPS = 20;
const BLOBS_PER_STEP = 500;
/** The daily job has more room than a request (at most about 25 D1 and 2 R2 calls a step). */
const CRON_STEPS = 200;
/** One poll of a waiting computer: a few steps, and not again for a few seconds. */
const POLL_STEPS = 4;
const POLL_LEASE_MS = 5000;
/** How old a computer's word about its keys may be. */
export const REPORT_MAX_AGE_MS = 30 * 24 * 3600_000;
/** An upload of a computer that has another key of the account may still be on its way to a commit. */
const UPLOAD_MS = 3600_000;

/**
 * SQL: something shows that computer d used key k. A wrapped copy, making the key, a proposal or an endorsement for it,
 * anything about a synced profile of the key (made it, uploaded to it, reports a base or a linked folder of it), or a
 * registration of it that was tried.
 */
const trace = (k: string) => `(EXISTS (SELECT 1 FROM device_keys dk WHERE dk.device_id = d.id AND dk.key_id = ${k}.key_id)
  OR ${k}.created_by_device = d.id
  OR EXISTS (SELECT 1 FROM key_verifier_votes v WHERE v.key_id = ${k}.key_id AND v.device_id = d.id)
  OR EXISTS (SELECT 1 FROM key_signs g WHERE g.key_id = ${k}.key_id AND g.device_id = d.id)
  OR EXISTS (SELECT 1 FROM key_endorsements e WHERE e.account_id = ${k}.account_id AND e.created_by_device = d.id AND ${k}.key_id IN (e.key_id, e.endorsed_by))
  OR EXISTS (SELECT 1 FROM profiles p WHERE p.account_id = ${k}.account_id AND p.key_id = ${k}.key_id AND (p.created_by = d.id
       OR EXISTS (SELECT 1 FROM snapshots s WHERE s.profile_id = p.id AND s.device_id = d.id)
       OR EXISTS (SELECT 1 FROM device_bases b WHERE b.profile_id = p.id AND b.device_id = d.id)
       OR EXISTS (SELECT 1 FROM device_variants w WHERE w.profile_id = p.id AND w.device_id = d.id)))
  OR EXISTS (SELECT 1 FROM audit_log a WHERE a.actor_email = 'device:' || d.id AND a.action IN ('key.self_register', 'key.self_denied') AND a.target = ${k}.key_id))`;

/** SQL: computer d has not said which keys it holds, not lately, or not all of them (`since` = oldest report that counts). */
const silent = (since: string) => `(d.keys_reported_at IS NULL OR d.keys_reported_at < ${since} OR d.keys_reported_more != 0)`;

/** SQL: computer d has key k. A sync that succeeded, with nothing telling with which key, counts for every key. */
const HOLDS = `(${trace("k")} OR (d.last_sync_at IS NOT NULL AND NOT EXISTS (SELECT 1 FROM account_keys o WHERE o.account_id = d.account_id AND ${trace("o")})))`;

interface Computer {
  id: string;
  name: string;
}

interface Plan {
  keys: string[];
  lost: string[];
  /** connected computers that have a key of the account */
  holders: Computer[];
  /** every connected computer: with a lost key, each must be confirmed as not having it */
  connected: (Computer & { last_seen_at: number | null; has_other_key: boolean })[];
  /** connected computers that cannot be counted as without a lost key: never said, not lately, or not all keys */
  unknown: (Computer & { why: "never" | "old" | "more" })[];
  /** removed computers that had a lost key */
  removed: (Computer & { revoked_at: number })[];
}

async function plan(env: Env, accountId: string): Promise<Plan> {
  const [k, h, c] = await env.DB.batch([
    env.DB.prepare("SELECT key_id FROM account_keys WHERE account_id = ?1 ORDER BY key_id").bind(accountId),
    env.DB.prepare(
      `SELECT k.key_id AS key_id, d.id AS id, d.name AS name FROM account_keys k
         JOIN devices d ON d.account_id = k.account_id AND d.revoked_at IS NULL
        WHERE k.account_id = ?1 AND ${HOLDS} ORDER BY d.name, d.id`,
    ).bind(accountId),
    env.DB.prepare("SELECT id, name, last_seen_at, keys_reported_at, keys_reported_more FROM devices WHERE account_id = ?1 AND revoked_at IS NULL ORDER BY name, id LIMIT 500").bind(accountId),
  ]);
  const keys = (k!.results as { key_id: string }[]).map((r) => r.key_id);
  const rows = h!.results as { key_id: string; id: string; name: string }[];
  const held = new Set(rows.map((r) => r.key_id));
  const lost = keys.filter((x) => !held.has(x));
  const holders = [...new Map(rows.map((r) => [r.id, { id: r.id, name: r.name }])).values()];
  const has = new Set(holders.map((x) => x.id));
  const rowsOf = c!.results as { id: string; name: string; last_seen_at: number | null; keys_reported_at: number | null; keys_reported_more: number }[];
  const connected = rowsOf.map((d) => ({ id: d.id, name: d.name, last_seen_at: d.last_seen_at, has_other_key: has.has(d.id) }));
  const since = Date.now() - REPORT_MAX_AGE_MS;
  const unknown: Plan["unknown"] = [];
  for (const d of lost.length ? rowsOf : []) {
    const why = d.keys_reported_at === null ? "never" : d.keys_reported_at < since ? "old" : d.keys_reported_more ? "more" : null;
    if (why) unknown.push({ id: d.id, name: d.name, why });
  }
  let removed: Plan["removed"] = [];
  if (lost.length) {
    removed = (
      await env.DB.prepare(
        `SELECT d.id AS id, d.name AS name, d.revoked_at AS revoked_at FROM devices d
          WHERE d.account_id = ?1 AND d.revoked_at IS NOT NULL
            AND EXISTS (SELECT 1 FROM account_keys k WHERE k.account_id = d.account_id AND k.key_id IN (SELECT value FROM json_each(?2)) AND ${HOLDS})
          ORDER BY d.revoked_at DESC LIMIT 20`,
      )
        .bind(accountId, JSON.stringify(lost))
        .all<{ id: string; name: string; revoked_at: number }>()
    ).results;
  }
  return { keys, lost, holders, connected, unknown, removed };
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
    can_start: p.lost.length > 0 && p.unknown.length === 0,
    holders: p.holders,
    unknown: p.unknown,
    confirm: p.lost.length > 0 && p.unknown.length === 0 ? p.connected : [],
    removed: p.removed,
    deletes: p.lost.length > 0 ? results.filter((r) => r.lost).map((r) => r.name) : [],
    keeps: results.filter((r) => !r.lost).map((r) => r.name),
  });
}

/** The one batch that starts it. */
export async function beginStartOver(env: Env, accountId: string, actorEmail: string, withoutKey: string[] = []): Promise<void> {
  if (await running(env, accountId)) return;
  const p = await plan(env, accountId);
  if (p.keys.length === 0) throw new HttpError(409, "nothing_to_start_over");
  if (p.lost.length === 0) throw new HttpError(409, "key_not_lost", { computers: p.holders.map((h) => h.name) });
  if (p.unknown.length) throw new HttpError(409, "computers_cannot_say", { computers: p.unknown.map((d) => d.name) });
  // the person said of exactly these computers that they do not have the key
  const said = new Set(withoutKey);
  const unconfirmed = p.connected.filter((d) => !said.has(d.id));
  if (unconfirmed.length || said.size !== p.connected.length) throw new HttpError(409, "computers_not_confirmed", { computers: unconfirmed.map((d) => d.name) });
  const full = p.lost.length === p.keys.length ? 1 : 0;
  const confirmed = JSON.stringify([...said]);
  const lost = JSON.stringify(p.lost);
  const now = Date.now();
  const lostSnaps = `snapshots s JOIN profiles p ON p.id = s.profile_id WHERE p.account_id = ?1 AND p.key_id IN (SELECT value FROM json_each(?2))`;
  const goneSnaps = `snapshots s JOIN removed_profiles r ON r.id = s.profile_id WHERE r.account_id = ?1 AND r.done = 0 AND (r.key_id IS NULL OR r.key_id IN (SELECT value FROM json_each(?2)))`;
  const count = await env.DB.prepare(`SELECT COUNT(*) AS n FROM profiles WHERE ${LOST_PROFILES}`).bind(accountId, lost, full).first<{ n: number }>();
  const inLost = "key_id IN (SELECT value FROM json_each(?2))";
  await guardedBatch(env, [
    // still nobody has a lost key, and no key was added since the look above
    guard(
      env,
      `(SELECT COUNT(*) FROM account_keys WHERE account_id = ?1) = ?3 AND NOT EXISTS (SELECT 1 FROM key_resets WHERE account_id = ?1)
       AND NOT EXISTS (SELECT 1 FROM account_keys k JOIN devices d ON d.account_id = k.account_id AND d.revoked_at IS NULL
                        WHERE k.account_id = ?1 AND k.key_id IN (SELECT value FROM json_each(?2)) AND ${HOLDS})
       AND (SELECT COUNT(*) FROM devices WHERE account_id = ?1 AND revoked_at IS NULL) = json_array_length(?4)
       AND NOT EXISTS (SELECT 1 FROM devices WHERE account_id = ?1 AND revoked_at IS NULL AND id NOT IN (SELECT value FROM json_each(?4)))
       AND NOT EXISTS (SELECT 1 FROM devices d WHERE d.account_id = ?1 AND d.revoked_at IS NULL AND ${silent("?5")})`,
      accountId,
      lost,
      p.keys.length,
      confirmed,
      now - REPORT_MAX_AGE_MS,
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
             -- profiles of a lost key that are removed for good already, whose rows are not all gone yet
             OR o.blob_id IN (SELECT sb.blob_id FROM snapshot_blobs sb WHERE sb.dead = 0 AND sb.snapshot_id IN (SELECT s.id FROM ${goneSnaps}))
             OR o.blob_id IN (SELECT s.manifest_blob FROM ${goneSnaps})
             OR (o.blob_id IN (SELECT id FROM blobs WHERE last_seen_at < ?3)
                 AND NOT EXISTS (SELECT 1 FROM snapshot_blobs sb WHERE sb.blob_id = o.blob_id AND sb.dead = 0)
                 AND NOT EXISTS (SELECT 1 FROM snapshots s WHERE s.manifest_blob = o.blob_id)))`,
        ).bind(accountId, lost, now - UPLOAD_MS),
    env.DB.prepare(
      `INSERT OR IGNORE INTO removed_profiles (id, account_id, deleted_at, removed_at, key_id)
       SELECT id, account_id, COALESCE(deleted_at, ?4), ?4, key_id FROM profiles WHERE ${LOST_PROFILES}`,
    ).bind(accountId, lost, full, now),
    // the names of what is deleted go from the audit lines; the lines stay
    env.DB.prepare(
      `UPDATE audit_log SET detail = json_remove(detail, '$.name', '$.previous_name')
        WHERE action IN ('profile.rename', 'profile.delete', 'profile.undelete', 'profile.purge') AND detail IS NOT NULL
          AND target IN (SELECT id FROM removed_profiles WHERE account_id = ?1 AND (?3 = 1 OR key_id IN (SELECT value FROM json_each(?2))))`,
    ).bind(accountId, lost, full),
    env.DB.prepare(`DELETE FROM backup_group_profiles WHERE profile_id IN (SELECT id FROM profiles WHERE ${LOST_PROFILES})`).bind(accountId, lost, full),
    env.DB.prepare(`DELETE FROM profiles WHERE ${LOST_PROFILES}`).bind(accountId, lost, full),
    env.DB.prepare(`DELETE FROM device_keys WHERE key_id IN (SELECT value FROM json_each(?1))`).bind(lost),
    env.DB.prepare(`DELETE FROM key_verifier_votes WHERE key_id IN (SELECT value FROM json_each(?1))`).bind(lost),
    env.DB.prepare(`DELETE FROM key_signs WHERE key_id IN (SELECT value FROM json_each(?1))`).bind(lost),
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
    auditStmt(env, actorEmail, "account.start_over", accountId, { keys: p.lost.length, profiles: count?.n ?? 0, kept_keys: p.keys.length - p.lost.length, computers_confirmed: said.size }),
  ]);
}

/**
 * (Also used to delete an account, accountDelete.ts.)
 * Take up to BLOBS_PER_STEP listed blobs from the account: its ownership goes unless a snapshot it keeps names them, and
 * what nobody else owns or names is deleted at once, marked first as gcBlobs does, so no upload can come to depend on it.
 * A blob leaves the list only when its object is dealt with, so only this account's own marks are ever finished here.
 * Returns how many left the list; fewer than given: another finisher has them just now.
 */
export async function releaseBlobs(env: Env, accountId: string, ids: string[], giveBack = false): Promise<number> {
  const list = JSON.stringify(ids);
  // some snapshot (of the profiles `join` allows) names the blob in `col`
  const named = (col: string, join = "") =>
    `(EXISTS (SELECT 1 FROM snapshot_blobs sb JOIN snapshots s ON s.id = sb.snapshot_id ${join} WHERE sb.blob_id = ${col} AND sb.dead = 0)
      OR EXISTS (SELECT 1 FROM snapshots s ${join} WHERE s.manifest_blob = ${col}))`;
  const mine = named("blob_owners.blob_id", "JOIN profiles p ON p.id = s.profile_id AND p.account_id = ?1");
  const unfinished = `SELECT id FROM blobs b WHERE b.deleting = 1 AND b.size > 0 AND b.id IN (SELECT value FROM json_each(?1))
       AND NOT EXISTS (SELECT 1 FROM blob_owners o WHERE o.blob_id = b.id)`;
  const [, , marked] = await env.DB.batch([
    env.DB.prepare(`DELETE FROM blob_owners WHERE account_id = ?1 AND blob_id IN (SELECT value FROM json_each(?2)) AND NOT ${mine}`).bind(accountId, list),
    env.DB.prepare(
      `UPDATE blobs SET deleting = 1 WHERE deleting = 0 AND id IN (SELECT value FROM json_each(?1))
         AND NOT EXISTS (SELECT 1 FROM blob_owners o WHERE o.blob_id = blobs.id) AND NOT ${named("blobs.id")}`,
    ).bind(list),
    env.DB.prepare(unfinished).bind(list),
  ]);
  await finishBlobs(env, (marked!.results as { id: string }[]).map((r) => r.id), {}, giveBack);
  const r = await env.DB.prepare(`DELETE FROM key_reset_blobs WHERE account_id = ?2 AND blob_id IN (SELECT value FROM json_each(?1)) AND blob_id NOT IN (${unfinished})`)
    .bind(list, accountId)
    .run();
  return r.meta.changes ?? 0;
}

/**
 * A key of an account with a full reset under way was made all the same: a Worker from before section 93 does not know
 * about resets (rolled back to, then updated again). Its uploads are not old data: nothing more is listed.
 */
const hasKeyAgain = async (env: Env, accountId: string) =>
  (await env.DB.prepare("SELECT 1 AS x FROM account_keys WHERE account_id = ?1 LIMIT 1").bind(accountId).first()) !== null;

/** One bounded round of a start over. True: it is over (or there is none). */
export async function advanceStartOver(env: Env, accountId: string, budget: Budget & { blobs?: number } = { steps: STEPS }): Promise<boolean> {
  const reset = await env.DB.prepare("SELECT full FROM key_resets WHERE account_id = ?1").bind(accountId).first<{ full: number }>();
  if (!reset) return true;
  // 1. the snapshot rows of the removed profiles, so that they name no blob any more
  const { results: pending } = await env.DB.prepare("SELECT id FROM removed_profiles WHERE account_id = ?1 AND done = 0").bind(accountId).all<{ id: string }>();
  for (const { id } of pending) {
    if (budget.steps <= 0 || !(await finishProfile(env, id, budget))) return false;
    budget.steps--; // one without versions costs calls too
  }
  // 2. the blobs
  let after = "";
  for (;;) {
    const { results } = await env.DB.prepare("SELECT blob_id AS id FROM key_reset_blobs WHERE account_id = ?1 AND blob_id > ?2 ORDER BY blob_id LIMIT ?3")
      .bind(accountId, after, budget.blobs ?? BLOBS_PER_STEP)
      .all<{ id: string }>();
    if (results.length === 0) {
      if (!reset.full || (await hasKeyAgain(env, accountId))) break;
      // uploaded while this ran: listed like the others
      const more = await env.DB.prepare("INSERT OR IGNORE INTO key_reset_blobs (account_id, blob_id) SELECT account_id, blob_id FROM blob_owners WHERE account_id = ?1")
        .bind(accountId)
        .run();
      if ((more.meta.changes ?? 0) === 0) break;
      after = "";
      continue;
    }
    if (budget.steps-- <= 0) return false;
    after = results[results.length - 1]!.id;
    await releaseBlobs(env, accountId, results.map((r) => r.id));
  }
  // 3. a new key is accepted again, once nothing is left (what another finisher holds is waited for)
  try {
    await guardedBatch(env, [
      guard(
        env,
        `NOT EXISTS (SELECT 1 FROM removed_profiles WHERE account_id = ?1 AND done = 0)
         AND NOT EXISTS (SELECT 1 FROM key_reset_blobs WHERE account_id = ?1)
         AND (?2 = 0 OR EXISTS (SELECT 1 FROM account_keys WHERE account_id = ?1)
              OR NOT EXISTS (SELECT 1 FROM blob_owners WHERE account_id = ?1))`,
        accountId,
        reset.full,
      ),
      env.DB.prepare("DELETE FROM key_resets WHERE account_id = ?1").bind(accountId),
      recomputeAccountStmt(env, accountId),
    ]);
  } catch (e) {
    // an upload landed just now: the next round takes it
    if (e instanceof HttpError && e.code === "conflict_retry") return false;
    throw e;
  }
  return true;
}

/** What the person ticked: the ids of the connected computers that do not have the key. */
function confirmedIds(v: unknown): string[] {
  if (v === undefined) return [];
  if (!Array.isArray(v) || v.length > 500 || !v.every((x) => typeof x === "string" && ULID_RE.test(x))) throw new HttpError(400, "invalid_id");
  return v as string[];
}

/**
 * POST /app/api/start-over {account_name, without_key}: start it, or go on with the one under way (nothing needed then).
 * Signed-in person only, for their own account. {running:true} = call again. Once it began, no answer says otherwise.
 */
export async function startOver(req: Request, env: Env, accountId: string, actorEmail: string, budget?: Budget): Promise<Response> {
  const body = await readJson(req, 64 * 1024);
  if (!(await running(env, accountId))) {
    const acc = await env.DB.prepare("SELECT name FROM accounts WHERE id = ?1").bind(accountId).first<{ name: string }>();
    if (typeof body.account_name !== "string" || !acc || body.account_name.trim() !== acc.name.trim()) throw new HttpError(400, "name_mismatch");
    try {
      await beginStartOver(env, accountId, actorEmail, confirmedIds(body.without_key));
    } catch (e) {
      // a second click: the first one began it meanwhile
      if (!(await running(env, accountId))) throw e;
    }
  }
  return json({ ok: true, running: !(await advanceStartOver(env, accountId, budget)) });
}

/** A waiting computer asked for its key (GET /api/me): a few steps, one request at a time. */
export async function moveStartOver(env: Env, accountId: string, budget: Budget = { steps: POLL_STEPS }): Promise<void> {
  const now = Date.now();
  const r = await env.DB.prepare("UPDATE key_resets SET moving_until = ?2 WHERE account_id = ?1 AND (moving_until IS NULL OR moving_until < ?3)")
    .bind(accountId, now + POLL_LEASE_MS, now)
    .run();
  if ((r.meta.changes ?? 0) === 1) await advanceStartOver(env, accountId, budget);
}

/** The cron: go on with start overs whose page was closed. */
export async function resumeStartOvers(env: Env): Promise<void> {
  const { results } = await env.DB.prepare("SELECT account_id FROM key_resets ORDER BY started_at LIMIT 20").all<{ account_id: string }>();
  const budget = { steps: CRON_STEPS };
  for (const { account_id } of results) await step(`start over of account ${account_id}`, () => advanceStartOver(env, account_id, budget), false);
}
