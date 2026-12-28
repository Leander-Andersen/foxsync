// The time limits (design section 117), run by the nightly clean-up: audit lines after 12 months, the rows of removed
// computers after 90 days. Each round is one D1 batch (a transaction), so stopping between rounds loses nothing.
import { KEEP_REVOKED_MS } from "./hardware";

export const AUDIT_KEEP_MS = 365 * 24 * 3600_000;
export const AUDIT_BATCH = 500;
export const COMPUTER_BATCH = 100;
const ROUNDS = 200;

/** SQL: the JSON array `old` with the values of the rows of `more` (a column v) added, each once. */
const added = (old: string, more: string) => `(SELECT json_group_array(v) FROM (SELECT value AS v FROM json_each(COALESCE(${old}, '[]')) UNION ${more}))`;

/**
 * Deletes log lines older than 12 months, oldest first, by the index on `at`. Before a line goes, what deleting an
 * account would have read from it is noted on the account (its earlier addresses, the accounts merged into it), and a
 * registration of a key on key_signs.
 */
export async function pruneAudit(env: Env, now = Date.now(), batch = AUDIT_BATCH, rounds = ROUNDS): Promise<number> {
  const before = now - AUDIT_KEEP_MS;
  const due = "SELECT id FROM audit_log WHERE at < ?1 ORDER BY at, id LIMIT ?2";
  // `had`: (account, value) as the due lines say; `up`: followed to the account it has been merged into since
  const carry = (column: "former_addresses" | "former_accounts", had: string) =>
    env.DB.prepare(
      `WITH RECURSIVE due (id) AS (${due}), had (acc, v) AS (${had}),
       up (acc, v) AS (SELECT acc, v FROM had UNION SELECT a.target, u.v FROM up u
         JOIN audit_log a ON a.action = 'account.merge' AND json_extract(a.detail, '$.source') = u.acc)
       UPDATE accounts SET ${column} = ${added(column, "SELECT v FROM up WHERE up.acc = accounts.id")}
        WHERE id IN (SELECT acc FROM up)`,
    ).bind(before, batch);
  const line = (actions: string) => `FROM due JOIN audit_log a ON a.id = due.id WHERE a.action IN (${actions}) AND json_valid(a.detail)`;
  let total = 0;
  for (let i = 0; i < rounds; i++) {
    const done = await env.DB.batch([
      env.DB.prepare(
        `INSERT OR IGNORE INTO key_signs (key_id, device_id)
         SELECT a.target, d.id FROM audit_log a JOIN devices d ON a.actor_email = 'device:' || d.id
           JOIN account_keys k ON k.key_id = a.target
          WHERE a.id IN (${due}) AND a.action = 'key.self_register'`,
      ).bind(before, batch),
      carry("former_addresses", `SELECT a.target, json_extract(a.detail, '$.email') ${line("'identity.attach', 'identity.detach'")}`),
      carry("former_addresses", `SELECT json_extract(a.detail, '$.account_id'), a.target ${line("'signup.approve', 'invite.accept'")} AND instr(a.target, '@') > 0`),
      carry("former_accounts", `SELECT a.target, json_extract(a.detail, '$.source') ${line("'account.merge'")}`),
      env.DB.prepare(`DELETE FROM audit_log WHERE id IN (${due})`).bind(before, batch),
    ]);
    const gone = done[done.length - 1]!.meta.changes ?? 0;
    total += gone;
    if (gone < batch) break;
  }
  return total;
}

/**
 * Removes computers revoked more than 90 days ago with what hangs on them. A blocked computer stays: the block is
 * shown with its name and lifted through its row. Versions, keys it made and log lines keep its id.
 */
export async function pruneComputers(env: Env, now = Date.now(), batch = COMPUTER_BATCH, rounds = ROUNDS): Promise<number> {
  const due = `SELECT d.id FROM devices d WHERE d.revoked_at IS NOT NULL AND d.revoked_at < ?1
    AND NOT EXISTS (SELECT 1 FROM hardware_blocks b WHERE b.device_id = d.id) ORDER BY d.revoked_at, d.id LIMIT ?2`;
  let total = 0;
  for (let i = 0; i < rounds; i++) {
    const stmt = (sql: string) => env.DB.prepare(sql).bind(now - KEEP_REVOKED_MS, batch);
    const hanging = ["access_tokens", "refresh_tokens", "enrollments", "device_keys", "key_verifier_votes", "key_signs", "device_variants", "device_bases", "device_hardware"];
    const done = await env.DB.batch([
      stmt(
        `UPDATE accounts SET former_computers = ${added("former_computers", `SELECT x.id FROM devices x WHERE x.account_id = accounts.id AND x.id IN (${due})`)}
          WHERE id IN (SELECT account_id FROM devices WHERE id IN (${due}))`,
      ),
      ...hanging.map((t) => stmt(`DELETE FROM ${t} WHERE device_id IN (${due})`)),
      stmt(`DELETE FROM devices WHERE id IN (${due})`),
    ]);
    const gone = done[done.length - 1]!.meta.changes ?? 0;
    total += gone;
    if (gone < batch) break;
  }
  return total;
}
