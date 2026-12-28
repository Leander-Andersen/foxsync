import { BUILTIN_LIMIT_BYTES, type Rules } from "./retention";
import { effectiveFor } from "./retentionConfig";
import { HttpError } from "./util";

/**
 * Per-account quotas (0.8.0, review finding WS-2). Every quota refusal uses this one error shape so the agent, the
 * local GUI and the web GUI can show the same message:
 *   HTTP 429 { error: "quota_exceeded", quota, limit, used, retry_after? }
 * quota is one of the QuotaKind values below. retry_after (seconds) is only set for the per-day commit limit.
 */
export type QuotaKind = "storage_bytes" | "snapshot_rows" | "commits_per_day";

/**
 * Built-in storage limit; an administrator can change the environment default (retention_settings) and override it per
 * account (accounts.quota_bytes, NULL = the default). 0.9.0: reaching it also triggers pruning (DESIGN section 34).
 */
export const DEFAULT_QUOTA_BYTES = BUILTIN_LIMIT_BYTES; // 20 GiB of stored blobs (R2), owner decision 2026-12-03
export const DEFAULT_QUOTA_SNAPSHOT_ROWS = 200_000; // snapshot_blobs rows per account
export const DEFAULT_QUOTA_COMMITS_PER_DAY = 2_000; // commits per account per UTC day

export function quotaExceeded(quota: QuotaKind, limit: number, used: number, retryAfter?: number): HttpError {
  const extra: Record<string, unknown> = { quota, limit, used };
  if (retryAfter !== undefined) extra.retry_after = retryAfter;
  return new HttpError(429, "quota_exceeded", extra);
}

const DAY_MS = 24 * 3600 * 1000;

/** UTC day number (days since the epoch) used as the key of the per-day commit counter. */
export function utcDay(now: number): number {
  return Math.floor(now / DAY_MS);
}

/** Seconds until the next UTC midnight (at least 1). */
export function secondsToUtcMidnight(now: number): number {
  return Math.max(1, Math.ceil(((utcDay(now) + 1) * DAY_MS - now) / 1000));
}

/** SQL: the administrator-set environment default limit (NULL while none is stored). */
const DEFAULT_LIMIT_SQL = "(SELECT storage_limit_bytes FROM retention_settings WHERE id = 1)";
/** SQL: the limit of the backup group of the account row being read (NULL while it has no group or the group none). */
const GROUP_LIMIT_SQL = "(SELECT g.storage_limit_bytes FROM backup_groups g WHERE g.id = accounts.backup_group_id)";
/** The columns the limit is made of, in a SELECT FROM accounts; limitOf() reads them. Every gate uses both. */
const LIMIT_COLUMNS = `used_bytes, quota_bytes, ${GROUP_LIMIT_SQL} AS group_bytes, ${DEFAULT_LIMIT_SQL} AS default_bytes`;

export interface Usage {
  storage_bytes_used: number;
  /** effective limit: the per-account override or the default */
  storage_bytes_limit: number;
  /** true when an administrator set the limit for this account */
  storage_bytes_overridden: boolean;
  commits_today: number;
  commits_per_day_limit: number;
  /** the backup retention rules in force for this account (read-only for devices; editing is admin/web only) */
  retention: { rules: Rules; rules_overridden: boolean };
}

/** One account's current usage against its limits (two indexed single-row reads). */
export async function getUsage(env: Env, accountId: string, now = Date.now()): Promise<Usage> {
  const figures = env.DB.batch([
    env.DB.prepare(`SELECT ${LIMIT_COLUMNS} FROM accounts WHERE id = ?1`).bind(accountId),
    env.DB.prepare("SELECT n FROM commit_counts WHERE account_id = ?1 AND day = ?2").bind(accountId, utcDay(now)),
  ]);
  const [[a, c], pol] = await Promise.all([figures, effectiveFor(env, accountId)]);
  const acc = a?.results[0] as StorageRow | undefined;
  const cnt = c?.results[0] as { n: number } | undefined;
  return {
    storage_bytes_used: acc?.used_bytes ?? 0,
    storage_bytes_limit: acc ? limitOf(acc) : DEFAULT_QUOTA_BYTES,
    storage_bytes_overridden: acc?.quota_bytes != null,
    commits_today: cnt?.n ?? 0,
    commits_per_day_limit: DEFAULT_QUOTA_COMMITS_PER_DAY,
    retention: { rules: pol.rules, rules_overridden: pol.rules_overridden },
  };
}

/**
 * Upload gate for a blob. `alreadyOwned` blobs (an idempotent re-send) never count. Refuses with the shared 429
 * shape when the blob would take the account past its storage limit. Soft limit: two uploads racing at the
 * boundary may both pass; the next one is refused.
 */
export async function checkStorage(env: Env, accountId: string, addBytes: number, alreadyOwned: boolean): Promise<void> {
  if (alreadyOwned) return;
  const room = storageRoom(await storageStmt(env, accountId).first<StorageRow>());
  if (!room) return; // account merged away: the later ownership insert is a no-op anyway
  if (room.used + addBytes > room.limit) throw quotaExceeded("storage_bytes", room.limit, room.used);
}

export interface StorageRow {
  used_bytes: number;
  quota_bytes: number | null;
  group_bytes: number | null;
  default_bytes: number | null;
}

/** The account's own limit, its group's, the server default's, the built-in one: the first that is set. */
const limitOf = (a: StorageRow): number => a.quota_bytes ?? a.group_bytes ?? a.default_bytes ?? DEFAULT_QUOTA_BYTES;

export function storageStmt(env: Env, accountId: string): D1PreparedStatement {
  return env.DB.prepare(`SELECT ${LIMIT_COLUMNS} FROM accounts WHERE id = ?1`).bind(accountId);
}

/** Bytes used and the effective limit; null when there is no such account. */
export function storageRoom(a: StorageRow | null | undefined): { used: number; limit: number } | null {
  return a ? { used: a.used_bytes, limit: limitOf(a) } : null;
}

/** Commit gate: refuses when today's commit counter of the account reached the daily limit. */
export async function checkCommits(env: Env, accountId: string, now = Date.now()): Promise<void> {
  const r = await env.DB.prepare("SELECT n FROM commit_counts WHERE account_id = ?1 AND day = ?2")
    .bind(accountId, utcDay(now))
    .first<{ n: number }>();
  const used = r?.n ?? 0;
  if (used >= DEFAULT_QUOTA_COMMITS_PER_DAY) {
    throw quotaExceeded("commits_per_day", DEFAULT_QUOTA_COMMITS_PER_DAY, used, secondsToUtcMidnight(now));
  }
}

/** Count one accepted commit against today. */
export async function countCommit(env: Env, accountId: string, now = Date.now()): Promise<void> {
  await env.DB.prepare(
    `INSERT INTO commit_counts (account_id, day, n) VALUES (?1, ?2, 1)
     ON CONFLICT (account_id, day) DO UPDATE SET n = n + 1`,
  )
    .bind(accountId, utcDay(now))
    .run();
}

/** SQL expression: the true stored bytes of the account row being updated. */
const TRUE_BYTES = `COALESCE((SELECT SUM(b.size) FROM blob_owners o JOIN blobs b ON b.id = o.blob_id WHERE o.account_id = accounts.id), 0)`;

/** Adjust an account's running byte counter (clamped at 0). For callers that delete blobs and know the size. */
export async function adjustUsedBytes(env: Env, accountId: string, delta: number): Promise<void> {
  await env.DB.prepare("UPDATE accounts SET used_bytes = MAX(0, used_bytes + ?2) WHERE id = ?1").bind(accountId, delta).run();
}

/** Statement that recomputes used_bytes of one account from the ground truth (used after an account merge). */
export function recomputeAccountStmt(env: Env, accountId: string): D1PreparedStatement {
  return env.DB.prepare(`UPDATE accounts SET used_bytes = ${TRUE_BYTES} WHERE id = ?1`).bind(accountId);
}

/**
 * Cron: correct every account's running counter against the truth (GC deletes blobs without touching the counter)
 * and drop old per-day commit counters. Runs after the GC pass.
 */
export async function reconcileQuotas(env: Env, now = Date.now()): Promise<void> {
  await env.DB.batch([
    env.DB.prepare(`UPDATE accounts SET used_bytes = ${TRUE_BYTES} WHERE used_bytes != ${TRUE_BYTES}`),
    env.DB.prepare("DELETE FROM commit_counts WHERE day < ?1").bind(utcDay(now) - 2),
  ]);
}
