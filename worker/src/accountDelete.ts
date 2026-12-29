// Deleting an account completely (DESIGN section 95): an administrator, on the website only. It cannot be undone.
//
// The request checks the refusals and the typed confirmation in the same D1 batch that locks the person out. Everything
// after that runs in slices that can stop anywhere and be repeated, driven by the page and the ten-minute cron:
// profiles (removed as purge.ts removes them), blobs (released as startover.ts releases them), audit lines, the other
// rows, and 20 minutes later once more for what a request under way wrote, then the account row.
import { asAdmin } from "./admins";
import { bootstrapAdmins, type Actor } from "./auth";
import { forgetAccount as forgetDiagnostics } from "./diag/store";
import { profileCalls } from "./profiles";
import { finishProfile, type Budget } from "./purge";
import { releaseBlobs } from "./startover";
import { HttpError, auditStmt, guard, guardedBatch, json, parseUlid, readJson, ulid } from "./util";

/** Requests of the account that were already let in are over by then (an access token lives 15 minutes). */
export const SWEEP_AFTER_MS = 20 * 60_000;
const LEASE_MS = 120_000;
/** One run from the page: how long, and how many slices. */
const PAGE_MS = 20_000;
const PAGE_STEPS = 40;
/** One run of the cron (a slice is at most about 25 D1 calls; D1 allows 10,000 per invocation). */
const CRON_STEPS = 200;
const PROFILES_PER_STEP = 50;
const BLOBS_PER_STEP = 500;
const AUDIT_PER_STEP = 500;
const REMOVED = '{"removed":true}';
/** A deletion that failed waits this long before the cron tries it again, doubled each time, up to the longest. */
const RETRY_MS = 5 * 60_000;
const RETRY_MAX_MS = 6 * 3600_000;

export type DeletionStep = "profiles" | "blobs" | "audit" | "rest" | "sweep";

/**
 * Every table of the database, and what a deletion does with it. test/workers/account-delete.test.ts reads the schema
 * and fails for a table that is not here, or a column naming a person, computer, profile or key that `refs` leaves out.
 * A new table needs its step here and in the functions below, and a row in the test's seed.
 */
export const TABLES: Record<string, { step: "lock" | "profiles" | "blobs" | "audit" | "rest" | "end" | "keep"; refs?: string[]; names?: string[]; at?: string; why: string }> = {
  accounts: { step: "end", refs: ["primary_key_id", "former_accounts", "former_computers", "former_addresses"], why: "the account row itself, last" },
  identities: { step: "lock", refs: ["email", "account_id"], why: "addresses of the account" },
  access_tokens: { step: "lock", refs: ["device_id"], why: "logins of its computers" },
  refresh_tokens: { step: "lock", refs: ["device_id"], why: "logins of its computers" },
  enrollments: { step: "lock", refs: ["account_id", "device_id"], why: "approvals of its computers" },
  admins: { step: "lock", refs: ["email"], names: ["added_by"], at: "added_at", why: "its addresses; in other rows, added_by is replaced" },
  signup_requests: { step: "lock", refs: ["email"], names: ["decided_by"], at: "decided_at", why: "its addresses; in other rows, decided_by is replaced" },
  invites: { step: "lock", refs: ["email", "account_id", "alias", "list_refused"], names: ["created_by"], at: "created_at", why: "its invitations; of one that names another person too only its address; in others, created_by is replaced" },
  profiles: { step: "profiles", refs: ["account_id", "key_id", "created_by"], why: "removed with their data" },
  snapshots: { step: "profiles", refs: ["profile_id", "device_id"], why: "versions of its profiles" },
  snapshot_blobs: { step: "profiles", why: "which files a version names" },
  layer_heads: { step: "profiles", refs: ["profile_id"], why: "heads of its profiles" },
  profile_refs: { step: "profiles", refs: ["profile_id"], why: "counters of its profiles" },
  blob_owners: { step: "blobs", refs: ["account_id"], why: "files it holds" },
  blobs: { step: "blobs", why: "a file nobody else holds is deleted, with its object; others stay" },
  audit_log: { step: "audit", refs: ["actor_email"], why: "lines stay with action and time, without the person" },
  devices: { step: "rest", refs: ["account_id"], why: "its computers" },
  device_keys: { step: "lock", refs: ["device_id", "key_id"], why: "wrapped keys" },
  problem_reports: { step: "rest", refs: ["account_id", "device_id"], why: "problem reports it sent" },
  usage_counters: { step: "rest", refs: ["account_id"], why: "what it used, for the Costs page" },
  device_variants: { step: "rest", refs: ["device_id", "profile_id"], why: "what its computers reported" },
  device_bases: { step: "rest", refs: ["device_id", "profile_id"], why: "what its computers reported" },
  // the key_id of the hardware tables names the server secret the hashes were made with, not an account key
  device_hardware: { step: "rest", refs: ["device_id", "key_id"], why: "hardware ids" },
  // A block stays: it is the server's, not the person's. Its device_id then names a computer that no longer exists,
  // which the Devices page lists as such and can lift.
  hardware_blocks: { step: "keep", refs: ["device_id", "account_id", "key_id"], names: ["blocked_by"], at: "blocked_at", why: "kept without the person: account and reason go" },
  hardware_block_parts: { step: "keep", why: "what a block recognises: keyed hashes of hardware" },
  hardware_exceptions: { step: "keep", names: ["made_by"], at: "made_at", why: "who a block lets in: keyed hashes of hardware; made_by is replaced" },
  hardware_refusals: { step: "rest", refs: ["account_id", "block_device_id", "key_id"], names: ["allowed_by"], at: "allowed_at", why: "its refused computers; in others, allowed_by is replaced" },
  account_keys: { step: "lock", refs: ["account_id", "key_id", "created_by_device"], why: "its keys" },
  key_verifier_votes: { step: "lock", refs: ["key_id", "device_id"], why: "proposals for its keys" },
  key_endorsements: { step: "lock", refs: ["account_id", "key_id", "endorsed_by", "created_by_device"], why: "endorsements of its keys" },
  key_signs: { step: "lock", refs: ["key_id", "device_id"], why: "which computer used which key" },
  self_delete_codes: { step: "rest", refs: ["account_id"], why: "a code that was mailed to confirm the deletion" },
  account_retention: { step: "rest", refs: ["account_id"], names: ["updated_by"], at: "updated_at", why: "its backup rules; in others, updated_by is replaced" },
  backup_group_profiles: { step: "rest", refs: ["profile_id"], why: "group membership of its profiles" },
  // `accounts` is a number; ids are inside entries and old
  backup_changes: { step: "rest", names: ["actor"], at: "at", why: "its ids and name go out of waiting and past changes; in others, actor is replaced" },
  usage_daily: { step: "rest", refs: ["account_id"], why: "its storage history" },
  commit_counts: { step: "rest", refs: ["account_id"], why: "its daily counter" },
  removed_profiles: { step: "rest", refs: ["account_id", "key_id"], why: "tombstones: no computer of the account can ask any more" },
  key_resets: { step: "rest", refs: ["account_id"], names: ["actor"], at: "started_at", why: "a start over (refused while one runs)" },
  key_reset_blobs: { step: "blobs", refs: ["account_id"], why: "the list of files the blobs step works from, filled at the lock" },
  account_deletions: { step: "keep", refs: ["account_id", "emails"], names: ["requested_by"], at: "requested_at", why: "the note that a deletion took place: counts, times, the administrator; addresses and ids are cleared at the end" },
  access_list_removals: { step: "keep", refs: ["email"], why: "addresses still to take off the login list; the row goes when that is done" },
  access_list_additions: { step: "lock", refs: ["email"], why: "addresses of the account that still had to go on the login list" },
  access_list_parked: { step: "lock", refs: ["email"], why: "what foxsync left on a list that is not connected any more: the person's addresses go, and the administrator is told once" },
  access_list_link: { step: "keep", names: ["updated_by"], at: "updated_at", why: "which login list the server uses; updated_by is replaced" },
  backup_groups: { step: "keep", names: ["updated_by"], at: "updated_at", why: "server settings; updated_by is replaced" },
  access_list_ours: { step: "keep", refs: ["email"], why: "addresses foxsync put on the login list; the lock sends this person's to access_list_removals, and the row goes with the entry" },
  mail_sends: { step: "keep", why: "when mails went out, for the limits: times only" },
  invite_state: { step: "keep", why: "the server's address and how the login list is doing, nothing of a person" },
  mail_settings: { step: "keep", refs: ["username", "from_address", "who_to_ask"], names: ["updated_by"], at: "updated_at", why: "the server's own mail account; updated_by is replaced" },
  retention_settings: { step: "keep", names: ["updated_by"], at: "updated_at", why: "server settings; updated_by is replaced" },
  server_settings: { step: "keep", names: ["updated_by"], at: "updated_at", why: "server settings; updated_by is replaced" },
  update_target: { step: "keep", names: ["updated_by"], at: "updated_at", why: "server settings; updated_by is replaced" },
  server_secrets: { step: "keep", why: "server salt, nothing of a person" },
  gc_state: { step: "keep", why: "cleanup counters, nothing of a person" },
};

interface Ids {
  accounts: string[];
  devices: string[];
  profiles: string[];
  keys: string[];
}

interface Job {
  id: string;
  account_id: string;
  step: DeletionStep;
  state: "running" | "failed" | "done";
  emails: string | null;
  ids: string | null;
  counts: string | null;
  requested_at: number;
  not_before: number;
  error_code: string | null;
  finished_at: number | null;
}

// ---- before ----

type Refusal = "own_account" | "bootstrap_admin" | "last_admin" | "start_over_running";

// loaded when used: the node tests read this file through jobs.ts, and the mail client needs the Workers runtime
const controller = async (env: Env) => (await import("./privacy")).controller(env);
const mailReady = async (env: Env) => (await import("./inviteMail")).mailReady(env);
const codes = () => import("./deleteCode");

/** The server setting that lets people delete their own account (design section 117). Off unless it is '1'. */
const SELF_ON = "EXISTS (SELECT 1 FROM server_settings WHERE key = 'self_delete' AND value = '1')";
const selfAllowed = async (env: Env) => (await env.DB.prepare(`SELECT ${SELF_ON} AS x`).first<{ x: number }>())?.x === 1;

interface Target {
  name: string;
  deletion: string | null;
  emails: string[];
  /** addresses the account had earlier and nobody else has now */
  former: string[];
  refused: Refusal | null;
}

/** An invitation still waiting for somebody, not for this account (?2); ?3 = now. */
const OPEN_ELSEWHERE = "n.used_at IS NULL AND n.withdrawn_at IS NULL AND n.expires_at > ?3 AND (n.account_id IS NULL OR n.account_id <> ?2)";

/**
 * Addresses this account (or one merged into it) had earlier, as the audit log and its invitations tell. One that another
 * account holds now, that waits for its own invitation or that is a bootstrap administrator's is left alone.
 */
async function formerAddresses(env: Env, accountId: string): Promise<string[]> {
  const mine = "IN (SELECT id FROM m)";
  // written by the invitations, which name it in auditActions.ts: not a line of this file's own
  const accepted = "invite" + ".accept";
  // (few UNIONs on purpose: D1 allows only a handful in one statement)
  const { results } = await env.DB.prepare(
    `WITH RECURSIVE m (id) AS (
       SELECT ?2
       UNION SELECT j.value FROM accounts o, json_each(o.former_accounts) j WHERE o.id = ?2
       UNION SELECT json_extract(a.detail, '$.source') FROM audit_log a JOIN m ON a.target = m.id
        WHERE a.action = 'account.merge' AND json_extract(a.detail, '$.source') IS NOT NULL),
     had (e) AS (
       SELECT j.value FROM accounts o, json_each(o.former_addresses) j WHERE o.id = ?2
       UNION
       SELECT json_extract(detail, '$.email') FROM audit_log
        WHERE action IN ('identity.attach', 'identity.detach') AND target ${mine} AND json_valid(detail)
       UNION SELECT j.value FROM audit_log a, json_each(json_array(a.target, CASE WHEN a.action = '${accepted}' THEN a.actor_email END)) j
        WHERE a.action IN ('signup.approve', '${accepted}') AND json_valid(a.detail) AND json_extract(a.detail, '$.account_id') ${mine}
       UNION SELECT j.value FROM invites n, json_each(json_array(n.email, n.alias)) j WHERE n.account_id ${mine})
     SELECT e FROM had WHERE instr(e, '@') > 0 AND e NOT IN (SELECT value FROM json_each(?1))
        AND NOT EXISTS (SELECT 1 FROM identities i WHERE i.email = had.e)
        AND NOT EXISTS (SELECT 1 FROM invites n WHERE (n.email = had.e OR n.alias = had.e) AND ${OPEN_ELSEWHERE})
      ORDER BY e`,
  )
    .bind(JSON.stringify([...bootstrapAdmins(env)]), accountId, Date.now())
    .all<{ e: string }>();
  return results.map((r) => r.e);
}

async function target(env: Env, actor: Actor, accountId: string, self = false): Promise<Target> {
  const [a, i, j, r, ad] = await env.DB.batch([
    env.DB.prepare("SELECT name FROM accounts WHERE id = ?1").bind(accountId),
    env.DB.prepare("SELECT email FROM identities WHERE account_id = ?1 ORDER BY created_at, email").bind(accountId),
    env.DB.prepare("SELECT id FROM account_deletions WHERE account_id = ?1").bind(accountId),
    env.DB.prepare("SELECT 1 AS x FROM key_resets WHERE account_id = ?1").bind(accountId),
    env.DB.prepare("SELECT email FROM admins"),
  ]);
  const acc = a!.results[0] as { name: string } | undefined;
  if (!acc) throw new HttpError(404, "account_not_found");
  const emails = (i!.results as { email: string }[]).map((x) => x.email);
  const boot = bootstrapAdmins(env);
  const former = await formerAddresses(env, accountId);
  const all = [...emails, ...former];
  const others = [...boot, ...(ad!.results as { email: string }[]).map((x) => x.email)].filter((e) => !all.includes(e));
  let refused: Refusal | null = null;
  if (!self && all.includes(actor.email)) refused = "own_account";
  else if (emails.some((e) => boot.has(e))) refused = "bootstrap_admin";
  // nobody would be left, or the one asking is not an administrator any more
  else if (!self && !others.includes(actor.email)) refused = "last_admin";
  // the only administrator may not leave
  else if (self && !others.length && (ad!.results as { email: string }[]).some((x) => all.includes(x.email))) refused = "last_admin";
  else if (r!.results.length) refused = "start_over_running";
  return { name: acc.name, deletion: (j!.results[0] as { id: string } | undefined)?.id ?? null, emails, former, refused };
}

async function sizes(env: Env, accountId: string) {
  return (await env.DB.prepare(
    `SELECT (SELECT COUNT(*) FROM devices WHERE account_id = ?1) AS devices,
            (SELECT COUNT(*) FROM profiles WHERE account_id = ?1) AS profiles,
            (SELECT COUNT(*) FROM snapshots s JOIN profiles p ON p.id = s.profile_id WHERE p.account_id = ?1) AS versions,
            (SELECT COUNT(*) FROM blob_owners WHERE account_id = ?1) AS blobs,
            (SELECT COALESCE(SUM(b.size), 0) FROM blob_owners o JOIN blobs b ON b.id = o.blob_id WHERE o.account_id = ?1) AS bytes`,
  )
    .bind(accountId)
    .first<{ devices: number; profiles: number; versions: number; blobs: number; bytes: number }>())!;
}

/** GET /app/api/admin/accounts/:id/deletion-preview */
export async function deletionPreview(env: Env, actor: Actor, raw: string): Promise<Response> {
  const id = parseUlid(raw);
  const t = await target(env, actor, id);
  const n = await sizes(env, id);
  return json({
    name: t.name,
    emails: t.emails.length,
    addresses: t.emails,
    /** addresses it had earlier: what stands under them goes too, administrator rights included */
    former_addresses: t.former,
    /** what has to be typed: one of the addresses, or the name of an account without one */
    confirm_with: t.emails.length ? "email" : "name",
    devices: n.devices,
    profiles: n.profiles,
    versions: n.versions,
    bytes: n.bytes,
    deletion_id: t.deletion,
    refused: t.deletion ? null : t.refused,
  });
}

// ---- the request: lock ----

/** POST /app/api/admin/accounts/:id/delete {confirm} -> 202 {deletion_id}. A second call returns the same id. */
export async function deleteAccount(req: Request, env: Env, actor: Actor, raw: string): Promise<Response> {
  return requestDeletion(req, env, actor, parseUlid(raw), false);
}

/** The setting, for the Admin page and the CLI. `mail`: a code can be mailed, without which nobody can delete themselves. */
export async function selfDeletionSetting(env: Env): Promise<Response> {
  return json({ allowed: await selfAllowed(env), mail: await mailReady(env) });
}

/** GET /app/api/account/deletion: what the person's own Settings page shows. */
export async function selfDeletionInfo(env: Env, actor: Actor, accountId: string): Promise<Response> {
  if (!(await selfAllowed(env))) return json({ allowed: false, contact: (await controller(env)).contact });
  const t = await target(env, actor, accountId, true);
  const n = await sizes(env, accountId);
  if (!(await mailReady(env))) return json({ allowed: true, no_mail: true, contact: (await controller(env)).contact });
  return json({ allowed: true, emails: t.emails, refused: t.refused, devices: n.devices, profiles: n.profiles, versions: n.versions, bytes: n.bytes });
}

/** POST /app/api/account/delete-code: mails the signed-in person the code that deleting asks for. */
export async function sendDeletionCode(env: Env, actor: Actor, accountId: string): Promise<Response> {
  if (!(await selfAllowed(env))) throw new HttpError(403, "self_delete_off");
  const t = await target(env, actor, accountId, true);
  if (t.refused) throw new HttpError(409, t.refused);
  await (await codes()).mailCode(env, accountId, actor.email);
  return json({ ok: true });
}

/**
 * POST /app/api/account/delete {confirm, code}: the person deletes their own account, on the website only, where the setting
 * allows it. The same deletion as an administrator's. The account is the signed-in person's: no id is taken.
 */
export async function deleteOwnAccount(req: Request, env: Env, actor: Actor, accountId: string): Promise<Response> {
  if (!(await selfAllowed(env))) throw new HttpError(403, "self_delete_off");
  return requestDeletion(req, env, actor, accountId, true);
}

async function requestDeletion(req: Request, env: Env, actor: Actor, id: string, self: boolean): Promise<Response> {
  const body = await readJson(req);
  const confirm = body.confirm;
  if (typeof confirm !== "string" || confirm.length > 254) throw new HttpError(400, "invalid_confirm");
  const t = await target(env, actor, id, self);
  if (t.deletion) return json({ deletion_id: t.deletion }, 202);
  if (t.refused) throw new HttpError(409, t.refused);
  // names in the same Unicode form, however the keyboard or an old client wrote them; nothing typed confirms nothing
  const plain = (v: string) => v.normalize("NFC").trim();
  const typed = t.emails.length ? confirm.trim().toLowerCase() : plain(confirm);
  if (!typed || (t.emails.length ? !t.emails.includes(typed) : typed !== plain(t.name))) throw new HttpError(409, "confirm_mismatch");
  // one's own: the mailed code, looked at last so that a mistyped address does not use it up
  if (self) await (await codes()).useCode(env, id, body.code);
  // what foxsync put on a login list that is not connected any more: its note goes with the person, so it is said now
  const old = await env.DB.prepare(
    `SELECT max(list_name) AS list_name, json_group_array(email) AS addresses FROM access_list_parked
      WHERE email IN (SELECT value FROM json_each(?1)) GROUP BY list_id`,
  )
    .bind(JSON.stringify([...t.emails, ...t.former]))
    .all<{ list_name: string | null; addresses: string }>();
  const by_hand = old.results.map((r) => ({ list_name: r.list_name, addresses: JSON.parse(r.addresses) as string[] }));
  try {
    const deletion_id = await lock(env, actor, id, t.emails.length ? typed : t.name, t.emails, t.former, self);
    return json({ deletion_id, ...(by_hand.length ? { remove_by_hand: by_hand } : {}) }, 202);
  } catch (e) {
    // a second click won, or something changed since the look above
    const other = await env.DB.prepare("SELECT id FROM account_deletions WHERE account_id = ?1").bind(id).first<{ id: string }>();
    if (other) return json({ deletion_id: other.id }, 202);
    throw e;
  }
}

/**
 * One batch: the refusals and the confirmation again, then the person is out. Logins, approvals, addresses, keys and what
 * is keyed by an address go here; a later step never deletes by address or by key id, so the person can be invited again
 * at once, and a computer connected with the old recovery key can make the same key id the new account's first one.
 * `typed`: the address typed, or for an account without one its name as stored.
 */
async function lock(env: Env, actor: Actor, accountId: string, typed: string, emails: string[], former: string[], self = false): Promise<string> {
  const now = Date.now();
  const id = ulid(now);
  const all = [...emails, ...former];
  const list = JSON.stringify(emails);
  const n = await sizes(env, accountId);
  const counts = { emails: all.length, ...n };
  // a person deleting themselves is never written down by address, not even for the minutes the deletion takes
  const by = self ? `deleted:${id}` : actor.label;
  const mine = "SELECT value FROM json_each(?1)";
  const computers = "SELECT id FROM devices WHERE account_id = ?1";
  const keys = "SELECT key_id FROM account_keys WHERE account_id = ?1";
  // another account's address
  const held = (col: string) => `EXISTS (SELECT 1 FROM identities h WHERE h.email = ${col} AND h.account_id <> ?2)`;
  const holder = (col: string) => `(SELECT account_id FROM identities h WHERE h.email = ${col} AND h.account_id <> ?2)`;
  const onAll = (sql: string, ...more: unknown[]) => env.DB.prepare(sql).bind(JSON.stringify(all), ...more);
  const onAccount = (sql: string) => env.DB.prepare(sql).bind(accountId);
  // one's own: the setting is still on and, for an administrator, another one is left. Otherwise: still an administrator
  const write = self
    ? async (stmts: D1PreparedStatement[]) =>
        guardedBatch(env, [
          guard(
            env,
            `${SELF_ON} AND (?2 = 1 OR NOT EXISTS (SELECT 1 FROM admins WHERE email IN (SELECT value FROM json_each(?1)))
              OR EXISTS (SELECT 1 FROM admins WHERE email NOT IN (SELECT value FROM json_each(?1))))`,
            JSON.stringify(all),
            [...bootstrapAdmins(env)].some((e) => !all.includes(e)) ? 1 : 0,
          ),
          ...stmts,
        ])
    : (stmts: D1PreparedStatement[]) => asAdmin(env, actor, stmts);
  await write([
    guard(
      env,
      `EXISTS (SELECT 1 FROM accounts WHERE id = ?1 AND deleting_at IS NULL)
       AND NOT EXISTS (SELECT 1 FROM key_resets WHERE account_id = ?1)
       AND (SELECT COUNT(*) FROM identities WHERE account_id = ?1) = json_array_length(?2)
       AND NOT EXISTS (SELECT 1 FROM identities WHERE account_id = ?1 AND email NOT IN (SELECT value FROM json_each(?2)))
       AND (EXISTS (SELECT 1 FROM identities WHERE account_id = ?1 AND email = ?3)
            OR (json_array_length(?2) = 0 AND EXISTS (SELECT 1 FROM accounts WHERE id = ?1 AND name = ?3)))`,
      accountId,
      list,
      typed,
    ),
    // nobody took one of the earlier addresses since the look above
    guard(
      env,
      `NOT EXISTS (SELECT 1 FROM identities WHERE email IN (SELECT value FROM json_each(?1)))
       AND NOT EXISTS (SELECT 1 FROM invites n WHERE (n.email IN (SELECT value FROM json_each(?1)) OR n.alias IN (SELECT value FROM json_each(?1))) AND ${OPEN_ELSEWHERE})`,
      JSON.stringify(former),
      accountId,
      now,
    ),
    env.DB.prepare("UPDATE accounts SET deleting_at = ?2, disabled_at = COALESCE(disabled_at, ?2), primary_key_id = NULL WHERE id = ?1").bind(accountId, now),
    env.DB.prepare(
      `INSERT INTO account_deletions (id, account_id, step, state, emails, ids, counts, requested_by, requested_at, not_before)
       VALUES (?1, ?2, 'profiles', 'running', ?3, json_object('accounts', json_array(?2), 'devices', json('[]'), 'profiles', json('[]'),
         'keys', (SELECT json_group_array(key_id) FROM account_keys WHERE account_id = ?2)), ?4, ?5, ?6, ?7)`,
    ).bind(id, accountId, JSON.stringify(all), JSON.stringify(counts), by, now, now + SWEEP_AFTER_MS),
    // the files, listed before anything can take their rows away: the deletion is done only when each is dealt with
    onAccount("INSERT OR IGNORE INTO key_reset_blobs (account_id, blob_id) SELECT account_id, blob_id FROM blob_owners WHERE account_id = ?1"),
    // only what foxsync put on the login list itself, and only this person's addresses
    onAll(
      `INSERT OR IGNORE INTO access_list_removals (email, requested_at)
       SELECT email, ?3 FROM invites WHERE list_added_by_us = 1 AND email IN (${mine})
       UNION SELECT email, ?3 FROM access_list_ours WHERE email IN (${mine})
       UNION SELECT alias, ?3 FROM invites WHERE alias_added_by_us = 1 AND alias IS NOT NULL
          AND (alias IN (${mine}) OR (email IN (${mine}) AND NOT ${held("alias")}))`,
      accountId,
      now,
    ),
    onAll(`DELETE FROM access_list_additions WHERE email IN (${mine})`),
    onAll(`DELETE FROM access_list_parked WHERE email IN (${mine})`),
    // so that a change of list does not put them aside under the old one
    onAll(`UPDATE access_list_removals SET of_deleted = 1 WHERE email IN (${mine})`),
    // an invitation that also names another account's address stays as that one's
    onAll(
      `UPDATE OR IGNORE invites SET email = alias, alias = NULL, list_added_by_us = alias_added_by_us, alias_added_by_us = 0,
         account_id = ${holder("invites.alias")}, used_at = COALESCE(used_at, ?3),
         mail_state = CASE WHEN mail_state IN ('queued', 'sending') THEN 'none' ELSE mail_state END
       WHERE email IN (${mine}) AND alias IS NOT NULL AND alias NOT IN (${mine}) AND ${held("invites.alias")}`,
      accountId,
      now,
    ),
    onAll(`DELETE FROM invites WHERE email IN (${mine})`),
    // somebody else's invitation loses this person's address only
    onAll(`UPDATE invites SET alias = NULL, alias_added_by_us = 0 WHERE alias IN (${mine})`),
    // no row that stays says that Cloudflare refused one of these
    onAll(`UPDATE invites SET list_refused = NULL, list_state = CASE WHEN list_state = 'failed' THEN 'pending' ELSE list_state END WHERE list_refused IN (${mine})`),
    env.DB.prepare(`UPDATE invites SET account_id = ${holder("invites.email")} WHERE account_id = ?2`).bind(null, accountId),
    // by the account's own rows only: a key id can be made again (a recovery key typed into a new account)
    ...["device_keys", "key_verifier_votes", "key_signs"].map((t) => onAccount(`DELETE FROM ${t} WHERE key_id IN (${keys})`)),
    onAccount("DELETE FROM key_endorsements WHERE account_id = ?1"),
    onAccount("DELETE FROM account_keys WHERE account_id = ?1"),
    onAccount(`DELETE FROM access_tokens WHERE device_id IN (${computers})`),
    onAccount(`DELETE FROM refresh_tokens WHERE device_id IN (${computers})`),
    onAccount(`DELETE FROM enrollments WHERE account_id = ?1 OR device_id IN (${computers})`),
    env.DB.prepare("UPDATE devices SET revoked_at = COALESCE(revoked_at, ?2) WHERE account_id = ?1").bind(accountId, now),
    onAll(`DELETE FROM admins WHERE email IN (${mine})`),
    onAll(`DELETE FROM signup_requests WHERE email IN (${mine})`),
    onAccount("DELETE FROM identities WHERE account_id = ?1"),
    auditStmt(env, by, "account.delete", id, { devices: n.devices, profiles: n.profiles, bytes: n.bytes, ...(self ? { by_person: true } : {}) }),
  ]);
  return id;
}

// ---- the steps ----

interface Run {
  env: Env;
  job: Job;
  emails: string[];
  ids: Ids;
  budget: Budget;
  until: number;
  /** what lease_until holds while the job is this runner's */
  lease: number;
}

/** The job went to another runner (or is done): this one writes nothing more. */
class LeaseLost extends Error {}

/** Asked before every slice: the lease lasts LEASE_MS from here, if it is still ours. */
async function renew(r: Run): Promise<void> {
  const next = Math.max(Date.now() + LEASE_MS, r.lease + 1);
  const res = await r.env.DB.prepare("UPDATE account_deletions SET lease_until = ?2 WHERE id = ?1 AND state != 'done' AND lease_until = ?3")
    .bind(r.job.id, next, r.lease)
    .run();
  if ((res.meta.changes ?? 0) !== 1) throw new LeaseLost();
  r.lease = next;
}

/** A batch that happens only while the lease is ours. */
async function write(r: Run, stmts: D1PreparedStatement[]): Promise<void> {
  await renew(r);
  await guardedBatch(r.env, [
    guard(r.env, "EXISTS (SELECT 1 FROM account_deletions WHERE id = ?1 AND state != 'done' AND lease_until = ?2)", r.job.id, r.lease),
    ...stmts,
  ]);
}

/** A column of the note itself, only while the lease is ours. */
async function note(r: Run, column: "ids" | "step" | "counts", value: string): Promise<void> {
  const res = await r.env.DB.prepare(`UPDATE account_deletions SET ${column} = ?2 WHERE id = ?1 AND state != 'done' AND lease_until = ?3`)
    .bind(r.job.id, value, r.lease)
    .run();
  if ((res.meta.changes ?? 0) !== 1) throw new LeaseLost();
}

const spent = (r: Run) => r.budget.steps <= 0 || Date.now() >= r.until;

/**
 * The ids of everything of the account, added to what is stored: the audit lines are found by them after the rows are
 * gone, and late writes are too. Accounts merged into this one count: older audit lines name them.
 */
async function gatherIds(r: Run): Promise<void> {
  const { env, ids } = r;
  const acc = r.job.account_id;
  const [d, p, k, m, f] = await env.DB.batch([
    env.DB.prepare("SELECT id FROM devices WHERE account_id = ?1 UNION SELECT j.value FROM accounts a, json_each(a.former_computers) j WHERE a.id = ?1").bind(acc),
    env.DB.prepare("SELECT id FROM profiles WHERE account_id = ?1 UNION SELECT id FROM removed_profiles WHERE account_id = ?1").bind(acc),
    env.DB.prepare("SELECT key_id AS id FROM account_keys WHERE account_id = ?1").bind(acc),
    env.DB.prepare(
      `WITH RECURSIVE m (id) AS (
         SELECT value FROM json_each(?1)
         UNION SELECT json_extract(a.detail, '$.source') FROM audit_log a JOIN m ON a.target = m.id
          WHERE a.action = 'account.merge' AND json_extract(a.detail, '$.source') IS NOT NULL)
       SELECT id FROM m`,
    ).bind(JSON.stringify([acc, ...ids.accounts])),
    env.DB.prepare("SELECT j.value AS id FROM accounts a, json_each(a.former_accounts) j WHERE a.id = ?1").bind(acc),
  ]);
  const add = (have: string[], rows: unknown[]) => [...new Set([...have, ...(rows as { id: string }[]).map((x) => x.id)])];
  ids.devices = add(ids.devices, d!.results);
  ids.profiles = add(ids.profiles, p!.results);
  ids.keys = add(ids.keys, k!.results);
  ids.accounts = add(ids.accounts, [...m!.results, ...f!.results]);
  // What belongs to another account by now (a Worker from before 0.13 can merge an account that is being deleted) is not
  // this job's any more.
  const [md, mp] = await env.DB.batch<{ id: string }>([
    env.DB.prepare("SELECT id FROM devices WHERE id IN (SELECT value FROM json_each(?1)) AND account_id <> ?2").bind(JSON.stringify(ids.devices), acc),
    env.DB.prepare(
      `SELECT id FROM profiles WHERE id IN (SELECT value FROM json_each(?1)) AND account_id <> ?2
       UNION SELECT id FROM removed_profiles WHERE id IN (SELECT value FROM json_each(?1)) AND account_id <> ?2`,
    ).bind(JSON.stringify(ids.profiles), acc),
  ]);
  const without = (have: string[], rows: { id: string }[]) => {
    const gone = new Set(rows.map((x) => x.id));
    return have.filter((x) => !gone.has(x));
  };
  ids.devices = without(ids.devices, md!.results);
  ids.profiles = without(ids.profiles, mp!.results);
  await note(r, "ids", JSON.stringify(ids));
}

/**
 * Profiles become tombstones, their Durable Object forgets everything and refuses from then on, and purge.ts removes the
 * rows. False: not finished.
 */
async function removeProfiles(r: Run): Promise<boolean> {
  const { env } = r;
  const acc = r.job.account_id;
  for (;;) {
    const now = Date.now();
    await write(r, [
      env.DB.prepare(
        `INSERT OR IGNORE INTO removed_profiles (id, account_id, deleted_at, removed_at, key_id)
         SELECT id, account_id, COALESCE(deleted_at, ?2), ?2, key_id FROM profiles WHERE account_id = ?1 LIMIT ${PROFILES_PER_STEP}`,
      ).bind(acc, now),
      env.DB.prepare("DELETE FROM profiles WHERE account_id = ?1 AND id IN (SELECT id FROM removed_profiles WHERE account_id = ?1)").bind(acc),
    ]);
    const { results } = await env.DB.prepare(`SELECT id FROM removed_profiles WHERE account_id = ?1 AND done = 0 ORDER BY id LIMIT ${PROFILES_PER_STEP}`)
      .bind(acc)
      .all<{ id: string }>();
    if (results.length === 0) return true;
    for (const { id } of results) {
      if (spent(r)) return false;
      await renew(r);
      await profileCalls(env, id).purge(); // waits for a commit under way
      if (!(await finishProfile(env, id, r.budget))) return false;
      r.budget.steps--;
    }
  }
}

/**
 * The files: the list of a start over (filled at the lock, late uploads added here), worked through the same way. Without
 * a snapshot left, only another owner keeps one. An entry leaves the list only when its object is gone or somebody else's.
 */
async function removeBlobs(r: Run): Promise<boolean> {
  const { env } = r;
  const acc = r.job.account_id;
  await write(r, [env.DB.prepare("INSERT OR IGNORE INTO key_reset_blobs (account_id, blob_id) SELECT account_id, blob_id FROM blob_owners WHERE account_id = ?1").bind(acc)]);
  let after = "";
  for (;;) {
    const { results } = await env.DB.prepare("SELECT blob_id AS id FROM key_reset_blobs WHERE account_id = ?1 AND blob_id > ?2 ORDER BY blob_id LIMIT ?3")
      .bind(acc, after, BLOBS_PER_STEP)
      .all<{ id: string }>();
    if (results.length === 0) break;
    if (spent(r)) return false;
    r.budget.steps--;
    after = results[results.length - 1]!.id;
    await renew(r);
    // R2 failing gives the marks back, so the same files can be uploaded while this waits for its next try
    await releaseBlobs(env, acc, results.map((x) => x.id), true);
  }
  // what another finisher holds stays listed and is waited for
  const left = await env.DB.prepare(
    "SELECT EXISTS (SELECT 1 FROM key_reset_blobs WHERE account_id = ?1) OR EXISTS (SELECT 1 FROM blob_owners WHERE account_id = ?1) AS x",
  )
    .bind(acc)
    .first<{ x: number }>();
  return !left?.x;
}

/** Repeat a bounded UPDATE until it finds nothing. */
async function drain(r: Run, stmt: () => D1PreparedStatement): Promise<boolean> {
  for (;;) {
    if (spent(r)) return false;
    r.budget.steps--;
    await renew(r);
    if (((await stmt().run()).meta.changes ?? 0) === 0) return true;
  }
}

/**
 * The audit log keeps action and time. Lines by the person: the actor becomes `deleted:<deletion id>`. Lines about them
 * (their account, computers, profiles, keys or addresses): target and detail go too. Matches by address or key id alone
 * only count up to the lock, so that a person invited again keeps their new history; a line written later by a request
 * that was under way names the account or one of its things. Columns in other tables that say who did something are
 * replaced the same way: what was written after the lock stays when the address has an account or rights again.
 */
async function scrubAudit(r: Run): Promise<boolean> {
  const { env, ids, emails } = r;
  const gone = `deleted:${r.job.id}`;
  const cut = r.job.requested_at;
  const forms = JSON.stringify(emails.flatMap((e) => [e, `device:${e}`]));
  const computers = JSON.stringify(ids.devices.map((d) => `device:${d}`));
  const about = JSON.stringify([...ids.accounts, ...ids.devices, ...ids.profiles]);
  const accounts = JSON.stringify(ids.accounts);
  const addresses = JSON.stringify(emails);
  const keys = JSON.stringify(ids.keys);
  const isIn = (i: number) => `IN (SELECT value FROM json_each(?${i}))`;
  // lines name an account as account_id, the ones about keys as account
  const names = (i: number) => `(json_valid(detail) AND (json_extract(detail, '$.account_id') ${isIn(i)} OR json_extract(detail, '$.account') ${isIn(i)}))`;

  const byPerson = () =>
    env.DB.prepare(
      `UPDATE audit_log SET actor_email = ?1 WHERE id IN (SELECT id FROM audit_log
         WHERE actor_email ${isIn(2)} OR (actor_email ${isIn(3)} AND (at <= ?4 OR target ${isIn(5)} OR ${names(6)})) LIMIT ${AUDIT_PER_STEP})`,
    ).bind(gone, computers, forms, cut, about, accounts);
  const aboutPerson = () =>
    env.DB.prepare(
      `UPDATE audit_log SET target = ?1, detail = '${REMOVED}' WHERE id IN (SELECT id FROM audit_log
         WHERE target ${isIn(2)} OR ${names(3)} OR (at <= ?4 AND target ${isIn(5)})
            -- a key id can be another account's before or after: a line that says so is not this one's
            OR (at <= ?4 AND target ${isIn(6)} AND NOT (json_valid(detail) AND json_extract(detail, '$.account') IS NOT NULL))
         LIMIT ${AUDIT_PER_STEP})`,
    ).bind(gone, about, accounts, cut, addresses, keys);
  // somebody else's line that only mentions an address or the account (rules by account id): the detail goes
  const mentions = () =>
    env.DB.prepare(
      `UPDATE audit_log SET detail = '${REMOVED}' WHERE id IN (SELECT a.id FROM audit_log a
         WHERE (a.at <= ?1 AND EXISTS (SELECT 1 FROM json_each(?2) e WHERE instr(lower(a.detail), '"' || e.value || '"') > 0
                                        OR instr(lower(a.detail), '"device:' || e.value || '"') > 0))
            OR EXISTS (SELECT 1 FROM json_each(?3) x WHERE instr(a.detail, '"' || x.value || '"') > 0) LIMIT ${AUDIT_PER_STEP})`,
    ).bind(cut, addresses, accounts);
  for (const s of [byPerson, aboutPerson, mentions]) if (!(await drain(r, s))) return false;

  await write(
    r,
    Object.entries(TABLES).flatMap(([table, t]) =>
      (t.names ?? []).map((col) =>
        env.DB.prepare(
          `UPDATE ${table} SET ${col} = ?1 WHERE ${col} IN (SELECT value FROM json_each(?2))
             AND (${t.at} IS NULL OR ${t.at} <= ?3 OR replace(${col}, 'device:', '') NOT IN (SELECT email FROM identities UNION SELECT email FROM admins))`,
        ).bind(gone, forms, cut),
      ),
    ),
  );
  return true;
}

/** What the diagnostics module keeps of the account, in its own database (DESIGN section 101). */
async function removeDiagnostics(r: Run): Promise<void> {
  await renew(r);
  try {
    await forgetDiagnostics(r.env, r.job.account_id, { accounts: r.ids.accounts, devices: r.ids.devices });
  } catch (e) {
    console.error("diagnostics of a deleted account", e instanceof Error ? e.name : typeof e);
    throw new HttpError(503, "diag_unavailable");
  }
}

/** Every other row, in one batch: they are few. What is another account's by now stays (see gatherIds). */
async function removeRows(r: Run): Promise<void> {
  const { env, ids } = r;
  const acc = r.job.account_id;
  const devs = JSON.stringify(ids.devices);
  const profs = JSON.stringify(ids.profiles);
  const isMine = "IN (SELECT value FROM json_each(?1))";
  const ownDevice = `device_id ${isMine} AND NOT EXISTS (SELECT 1 FROM devices x WHERE x.id = device_id AND x.account_id <> ?2)`;
  const ownProfile = `profile_id ${isMine} AND NOT EXISTS (SELECT 1 FROM profiles x WHERE x.id = profile_id AND x.account_id <> ?2)
    AND NOT EXISTS (SELECT 1 FROM removed_profiles x WHERE x.id = profile_id AND x.account_id <> ?2)`;
  const byAccount = [
    "account_retention", "usage_daily", "usage_counters", "problem_reports", "commit_counts", "account_keys", "key_endorsements", "key_resets", "key_reset_blobs",
    "removed_profiles", "identities", "enrollments", "invites", "hardware_refusals", "self_delete_codes",
  ].map((t) => env.DB.prepare(`DELETE FROM ${t} WHERE account_id = ?1`).bind(acc));
  const by = (tables: string[], where: string, values: string) => tables.map((t) => env.DB.prepare(`DELETE FROM ${t} WHERE ${where}`).bind(values, acc));
  // backup changes (DESIGN section 97) hold ids inside JSON, and the account's name where the change was about it
  const accounts = JSON.stringify(ids.accounts);
  const about = JSON.stringify([...ids.accounts, ...ids.profiles]);
  const changes = env.DB.prepare(
    `UPDATE backup_changes SET
       name = CASE WHEN action IN ('account.quota', 'account.merge', 'backup.cancel')
                    AND EXISTS (SELECT 1 FROM json_each(?1) x WHERE instr(entries || old, '"' || x.value || '"') > 0) THEN '' ELSE name END,
       entries = CASE WHEN json_valid(entries) THEN
         (SELECT json_group_array(json(j.value)) FROM json_each(entries) j WHERE json_extract(j.value, '$.id') NOT IN (SELECT value FROM json_each(?2)))
         ELSE '[]' END,
       old = CASE WHEN json_valid(old) THEN json_object(
         'a', json((SELECT json_group_object(j.key, json(j.value)) FROM json_each(old, '$.a') j WHERE j.key NOT IN (SELECT value FROM json_each(?2)))),
         'p', json((SELECT json_group_object(j.key, json(j.value)) FROM json_each(old, '$.p') j WHERE j.key NOT IN (SELECT value FROM json_each(?2))))
       ) ELSE '' END
     WHERE EXISTS (SELECT 1 FROM json_each(?2) x WHERE instr(entries || old, '"' || x.value || '"') > 0)`,
  ).bind(accounts, about);
  await write(r, [
    changes,
    // a block stays, without the person and without the reason, which may name them; before the computers go
    env.DB.prepare(`UPDATE hardware_blocks SET account_id = NULL, reason = NULL WHERE account_id = ?2 OR (${ownDevice})`).bind(devs, acc),
    ...by(["access_tokens", "refresh_tokens", "enrollments", "device_keys", "key_verifier_votes", "key_signs", "device_variants", "device_bases", "device_hardware"], ownDevice, devs),
    ...by(["layer_heads", "profile_refs", "backup_group_profiles", "device_variants", "device_bases"], ownProfile, profs),
    // versions a commit under way wrote for a profile that was already gone
    ...by(["snapshot_blobs"], `snapshot_id IN (SELECT id FROM snapshots WHERE ${ownProfile})`, profs),
    ...by(["snapshots"], ownProfile, profs),
    ...byAccount,
    env.DB.prepare("DELETE FROM devices WHERE account_id = ?1").bind(acc),
  ]);
}

/** The account row goes and the note keeps nothing that points to the person. False: something arrived just now. */
async function end(r: Run): Promise<boolean> {
  const { env } = r;
  const acc = r.job.account_id;
  try {
    await write(r, [
      guard(
        env,
        `NOT EXISTS (SELECT 1 FROM profiles WHERE account_id = ?1) AND NOT EXISTS (SELECT 1 FROM devices WHERE account_id = ?1)
         AND NOT EXISTS (SELECT 1 FROM blob_owners WHERE account_id = ?1) AND NOT EXISTS (SELECT 1 FROM identities WHERE account_id = ?1)
         AND NOT EXISTS (SELECT 1 FROM key_reset_blobs WHERE account_id = ?1)`,
        acc,
      ),
      env.DB.prepare("DELETE FROM accounts WHERE id = ?1").bind(acc),
      env.DB.prepare(
        "UPDATE account_deletions SET state = 'done', emails = NULL, ids = NULL, account_id = id, error_code = NULL, lease_until = NULL, finished_at = ?2 WHERE id = ?1",
      ).bind(r.job.id, Date.now()),
    ]);
  } catch (e) {
    if (e instanceof HttpError && e.code === "conflict_retry") return false;
    throw e;
  }
  return true;
}

const ORDER: DeletionStep[] = ["profiles", "blobs", "audit", "rest", "sweep"];

async function pass(r: Run, step: DeletionStep): Promise<boolean> {
  if (step === "profiles") return removeProfiles(r);
  if (step === "blobs") return removeBlobs(r);
  if (step === "audit") return scrubAudit(r);
  await removeDiagnostics(r);
  await removeRows(r);
  return true;
}

/**
 * Go on with one deletion until it is done, has to wait, or `until`/`budget` is used up. One runner at a time: the lease
 * is renewed before every slice, and nothing is written once it is another's. A failure is noted on the job, which the
 * cron takes up again later, each time after a longer wait.
 */
export async function advanceDeletion(env: Env, id: string, until: number, budget: Budget = { steps: CRON_STEPS }): Promise<void> {
  const now = Date.now();
  const job = await env.DB.prepare(
    `UPDATE account_deletions SET lease_until = ?2, state = 'running', tried_at = ?3 WHERE id = ?1 AND state != 'done' AND (lease_until IS NULL OR lease_until < ?3)
     RETURNING id, account_id, step, state, emails, ids, counts, requested_at, not_before, error_code, finished_at`,
  )
    .bind(id, now + LEASE_MS, now)
    .first<Job>();
  if (!job) return;
  const r: Run = { env, job, emails: [], ids: { accounts: [], devices: [], profiles: [], keys: [] }, budget, until, lease: now + LEASE_MS };
  budget.until = until;
  budget.alive = () => renew(r);
  try {
    if (job.ids) r.ids = JSON.parse(job.ids) as Ids;
    r.emails = JSON.parse(job.emails ?? "[]") as string[];
    // the account row is gone before the end: an older Worker merged the account into another one
    if (!(await env.DB.prepare("SELECT 1 AS x FROM accounts WHERE id = ?1").bind(job.account_id).first())) {
      await note(r, "counts", JSON.stringify({ ...JSON.parse(job.counts ?? "{}"), merged_away: true }));
    }
    for (let step = job.step; ; ) {
      if (step === "sweep") {
        if (Date.now() < job.not_before) break;
        // everything once more, for what a request let in before the lock wrote since
        await gatherIds(r);
        let all = true;
        for (const s of ORDER.slice(0, -1)) if (!(all = await pass(r, s))) break;
        if (all && (await end(r))) return;
        break;
      }
      await gatherIds(r);
      if (!(await pass(r, step))) break;
      step = ORDER[ORDER.indexOf(step) + 1]!;
      await note(r, "step", step);
    }
    await env.DB.prepare("UPDATE account_deletions SET lease_until = NULL, error_code = NULL, tries = 0, next_at = NULL WHERE id = ?1 AND state != 'done' AND lease_until = ?2")
      .bind(id, r.lease)
      .run();
  } catch (e) {
    if (e instanceof LeaseLost) return;
    const code = e instanceof HttpError ? e.code : "internal";
    console.error(`account deletion ${id} failed`, e instanceof Error ? e.name + ": " + e.message.slice(0, 200) : typeof e);
    await env.DB.prepare(
      `UPDATE account_deletions SET state = 'failed', error_code = ?2, lease_until = NULL, next_at = ?3 + MIN(?4 << MIN(tries, 10), ?5), tries = tries + 1
        WHERE id = ?1 AND state != 'done' AND lease_until = ?6`,
    )
      .bind(id, code, Date.now(), RETRY_MS, RETRY_MAX_MS, r.lease)
      .run();
  }
}

/**
 * The ten-minute cron (jobs.ts). A deletion that waits for its second round, or for its next try after a failure, is not
 * looked at before its time. Failing ones come after the others, and among equals the one not tried for longest.
 */
export async function runDeletions(env: Env, until: number): Promise<void> {
  const { results } = await env.DB.prepare(
    `SELECT id FROM account_deletions WHERE state IN ('running', 'failed') AND (step != 'sweep' OR not_before <= ?1)
        AND (next_at IS NULL OR next_at <= ?1) AND (lease_until IS NULL OR lease_until < ?1)
      ORDER BY tries, COALESCE(tried_at, 0), requested_at LIMIT 5`,
  )
    .bind(Date.now())
    .all<{ id: string }>();
  const budget = { steps: CRON_STEPS };
  for (const { id } of results) {
    if (Date.now() >= until) break;
    await advanceDeletion(env, id, until, budget);
  }
}

// ---- progress ----

async function status(env: Env, id: string) {
  const j = await env.DB.prepare(
    `SELECT d.id AS id, d.account_id AS account_id, d.step AS step, d.state AS state, d.emails AS emails, d.counts AS counts,
            d.requested_at AS requested_at, d.not_before AS not_before, d.error_code AS error_code, d.finished_at AS finished_at, d.tries AS tries, d.next_at AS next_at, a.name AS name
       FROM account_deletions d LEFT JOIN accounts a ON a.id = d.account_id WHERE d.id = ?1`,
  )
    .bind(id)
    .first<Job & { name: string | null; tries: number; next_at: number | null }>();
  if (!j) throw new HttpError(404, "deletion_not_found");
  const { merged_away, ...counts } = JSON.parse(j.counts ?? "{}") as { profiles?: number; blobs?: number; merged_away?: boolean };
  let done = 0;
  let of = 0;
  let listPending: number | null = null;
  let filesWaiting = 0;
  if (j.state !== "done") {
    const left = async (sql: string) => (await env.DB.prepare(sql).bind(j.account_id).first<{ n: number }>())?.n ?? 0;
    if (j.step === "profiles") {
      of = counts.profiles ?? 0;
      done = Math.max(0, of - (await left("SELECT (SELECT COUNT(*) FROM profiles WHERE account_id = ?1) + (SELECT COUNT(*) FROM removed_profiles WHERE account_id = ?1 AND done = 0) AS n")));
    }
    // files not yet gone from the storage (or found to be somebody else's too)
    if (j.step !== "profiles") filesWaiting = await left("SELECT COUNT(*) AS n FROM key_reset_blobs WHERE account_id = ?1");
    if (j.step === "blobs") {
      of = counts.blobs ?? 0;
      done = Math.max(0, of - filesWaiting);
    }
    listPending = (await env.DB.prepare("SELECT COUNT(*) AS n FROM access_list_removals WHERE email IN (SELECT value FROM json_each(?1))")
      .bind(j.emails ?? "[]")
      .first<{ n: number }>())!.n;
  }
  return {
    id: j.id,
    state: j.state,
    step: j.step,
    done,
    of,
    error_code: j.error_code,
    /** how often in a row it failed, and when the cron tries again */
    tries: j.tries,
    retry_at: j.state === "failed" ? j.next_at : null,
    files_waiting: filesWaiting,
    /** an older Worker merged the account into another one meanwhile: what moved there was not deleted */
    merged_away: merged_away === true,
    requested_at: j.requested_at,
    finished_at: j.finished_at,
    /** nothing more happens before this time (the second round) */
    waits_until: j.state === "running" && j.step === "sweep" ? j.not_before : null,
    name: j.name,
    counts,
    list_pending: listPending,
  };
}

/** GET /app/api/admin/deletions/:id */
export async function getDeletion(env: Env, raw: string): Promise<Response> {
  return json(await status(env, parseUlid(raw)));
}

/** GET /app/api/admin/deletions?state=running|failed|done */
export async function listDeletions(env: Env, url: URL): Promise<Response> {
  const state = url.searchParams.get("state");
  if (state !== null && state !== "running" && state !== "failed" && state !== "done") throw new HttpError(400, "invalid_state");
  const { results } = await env.DB.prepare("SELECT id FROM account_deletions WHERE (?1 IS NULL OR state = ?1) ORDER BY requested_at DESC, id DESC LIMIT 50")
    .bind(state)
    .all<{ id: string }>();
  return json({ deletions: await Promise.all(results.map((x) => status(env, x.id))) });
}

/** POST /app/api/admin/deletions/:id/run: work for up to 20 seconds, then answer as GET does. */
export async function runDeletion(env: Env, raw: string): Promise<Response> {
  const id = parseUlid(raw);
  await advanceDeletion(env, id, Date.now() + PAGE_MS, { steps: PAGE_STEPS });
  return json(await status(env, id));
}

/** The server setting itself, for administrators. */
export async function setSelfDeletion(req: Request, env: Env, actor: Actor): Promise<Response> {
  const { allowed } = await readJson(req);
  if (typeof allowed !== "boolean") throw new HttpError(400, "invalid_allowed");
  if (allowed && !(await mailReady(env))) throw new HttpError(409, "mail_not_set_up");
  await asAdmin(env, actor, [
    env.DB.prepare(
      "INSERT INTO server_settings (key, value, updated_at, updated_by) VALUES ('self_delete', ?1, ?2, ?3) ON CONFLICT(key) DO UPDATE SET value = ?1, updated_at = ?2, updated_by = ?3",
    ).bind(allowed ? "1" : "0", Date.now(), actor.label),
    auditStmt(env, actor.label, "account.self_delete", null, { allowed }),
  ]);
  return selfDeletionSetting(env);
}

/** After the answer to a person who deleted their own account: nobody is left to drive it from a page. */
export const startDeletion = (env: Env, id: string) => advanceDeletion(env, id, Date.now() + PAGE_MS, { steps: PAGE_STEPS });
