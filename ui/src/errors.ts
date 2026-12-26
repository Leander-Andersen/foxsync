/** How long an approval code lasts (worker/src/enroll.ts ENROLL_TTL_MS), for the pages that have no expires_at. */
export const ENROLL_CODE_MINUTES = 10;

/** Human wording for server error codes (pure, unit tested). `extra` is the rest of the JSON error body. */
const KNOWN: Record<string, string> = {
  profile_not_found: "That profile does not exist (or was deleted).",
  device_not_found: "That device does not exist.",
  no_pending_enrollment: `No pending enrollment has that code. It may have expired (they last ${ENROLL_CODE_MINUTES} minutes), been approved already, or been typed wrongly.`,
  invalid_user_code: "That is not a valid code. Codes look like ABCD-2345.",
  unknown_snapshot: "That version no longer exists.",
  cross_site_blocked: "The request was blocked because it did not come from this page.",
  invalid_name: "Names must be 1 to 100 characters without control characters.",
  no_account: "This email has no foxsync account yet. Ask for access first.",
  account_disabled: "This account was disabled by an administrator.",
  forbidden: "Only administrators can do that.",
  last_identity: "An account must keep at least one email. Attach another email first, then remove this one.",
  last_admin: "This is the last administrator and there is no server-configured admin, so it cannot be removed. Add another admin first.",
  bootstrap_admin: "This admin is set in the server configuration (BOOTSTRAP_ADMINS) and cannot be removed here.",
  conflict_retry: "Something changed at the same moment. Nothing was done; try again.",
  identity_exists: "That email already belongs to an account.",
  identity_not_found: "That email is not attached to this account.",
  account_not_found: "That account does not exist (it may have been merged away). Reload the list.",
  admin_not_found: "That email is not an admin.",
  no_pending_signup: "There is no pending request from that email (it was already decided).",
  already_has_account: "This email already has an account.",
  too_many_signups: "There are too many open requests right now. Try again later.",
  same_account: "Choose a different account to merge from.",
  invalid_email: "That does not look like an email address.",
  invalid_account_id: "Choose an account.",
  sync_request_too_soon: "The computers were asked a moment ago. Give them a few seconds before asking again.",
  invalid_push_every_min: "Upload interval: choose a whole number of minutes from 1 to 240.",
  invalid_poll_every_min: "Check interval: choose a whole number of minutes from 1 to 60.",
  too_many_wrong_codes: "Too many wrong codes in a short time. Wait ten minutes and try again.",
  invalid_quota_bytes: "Enter a size from 100 MiB to 1 PB, or clear the field to use the default.",
  quota_below_100_mib: "The limit cannot be smaller than 100 MiB: the next cleanup would remove all older versions of this account.",
  account_has_no_key: "The account has no encryption key yet. Enroll the first device first.",
};

/** A size in the plain units people know (1 GB = 1024 MB, so the default 20 GiB limit reads "20 GB"). Same wording as the agent. */
export function quotaBytes(n: number): string {
  const u = ["B", "KB", "MB", "GB", "TB"];
  let v = n;
  let i = 0;
  while (v >= 1024 && i < u.length - 1) {
    v /= 1024;
    i++;
  }
  if (i === 0) return `${Math.round(v)} B`;
  return `${v.toFixed(1).replace(/\.0$/, "")} ${u[i]}`;
}

/** The plain sentence for a 429 quota_exceeded answer (same wording as the agent prints). */
export function quotaMessage(extra?: Record<string, unknown>): string {
  const n = (k: string) => (typeof extra?.[k] === "number" ? (extra[k] as number) : 0);
  switch (extra?.quota) {
    case "storage_bytes":
      return `Storage is full (${quotaBytes(n("used"))} of ${quotaBytes(n("limit"))}). Delete profiles you no longer need and choose Delete now in the list of deleted profiles, or ask your administrator for more.`;
    case "commits_per_day": {
      const s = n("retry_after");
      const wait = s >= 5400 ? `${Math.round(s / 3600)} hours` : s >= 90 ? `${Math.round(s / 60)} minutes` : "a minute";
      return `Daily sync limit reached: ${n("limit")} syncs today.${s > 0 ? ` It resets at midnight UTC (in ${wait}).` : ""}`;
    }
    case "snapshot_rows":
      return "Snapshot limit reached for this account. Delete profiles you no longer need and choose Delete now in the list of deleted profiles, or ask your administrator for more.";
  }
  return "A usage limit of this account was reached. Ask the administrator.";
}

function hours(ms: unknown): string {
  const n = typeof ms === "number" && ms > 0 ? ms : 0;
  const h = Math.ceil(n / 3_600_000);
  return h <= 1 ? "in about an hour" : `in about ${h} hours`;
}

export function friendlyError(status: number, code: string, extra?: Record<string, unknown>): string {
  if (code === "signup_cooldown") return `Your last request was denied. You can ask again ${hours(extra?.retry_after_ms)}.`;
  if (code === "quota_exceeded") return quotaMessage(extra);
  const k = KNOWN[code];
  if (k) return k;
  if (status === 401 || status === 403) return "You are not signed in, or the session expired. Reload the page.";
  if (status === 503) return "The server is not configured for this yet (" + code + ").";
  return `The server refused the request (${status} ${code}).`;
}
