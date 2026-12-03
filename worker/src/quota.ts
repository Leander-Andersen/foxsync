import { HttpError } from "./util";

/**
 * Per-account quotas (0.8.0, review finding WS-2). Every quota refusal uses this one error shape so the agent, the
 * local GUI and the web GUI can show the same message:
 *   HTTP 429 { error: "quota_exceeded", quota, limit, used, retry_after? }
 * quota is one of the QuotaKind values below. retry_after (seconds) is only set for the per-day commit limit.
 */
export type QuotaKind = "storage_bytes" | "snapshot_rows" | "commits_per_day";

/** Defaults; an administrator can override storage per account (accounts.quota_bytes, NULL = default). */
export const DEFAULT_QUOTA_BYTES = 20 * 1024 * 1024 * 1024; // 20 GiB of stored blobs (R2), owner decision 2026-12-03
export const DEFAULT_QUOTA_SNAPSHOT_ROWS = 200_000; // snapshot_blobs rows per account
export const DEFAULT_QUOTA_COMMITS_PER_DAY = 2_000; // commits per account per UTC day

export function quotaExceeded(quota: QuotaKind, limit: number, used: number, retryAfter?: number): HttpError {
  const extra: Record<string, unknown> = { quota, limit, used };
  if (retryAfter !== undefined) extra.retry_after = retryAfter;
  return new HttpError(429, "quota_exceeded", extra);
}
