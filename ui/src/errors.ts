import { GENERAL } from "./errmap/general.ts";
import { ACCOUNTS } from "./errmap/accounts.ts";
import { BACKUP } from "./errmap/backup.ts";
import { DEVICES } from "./errmap/devices.ts";
import { AUDIT } from "./errmap/audit.ts";
import { MAIL } from "./errmap/mail.ts";
import { INVITES } from "./errmap/invites.ts";
import { DELETION } from "./errmap/deletion.ts";
export { ENROLL_CODE_MINUTES } from "./errmap/enrollTtl.ts";

/** Human wording for server error codes (pure, unit tested). `extra` is the rest of the JSON error body. */
const KNOWN: Record<string, string> = { ...GENERAL, ...ACCOUNTS, ...BACKUP, ...DEVICES, ...AUDIT, ...MAIL, ...INVITES, ...DELETION };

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
      return "Limit of saved versions reached for this account. Delete profiles you no longer need and choose Delete now in the list of deleted profiles, or ask your administrator for more.";
  }
  return "A usage limit of this account was reached. Ask the administrator.";
}

function hours(ms: unknown): string {
  const n = typeof ms === "number" && ms > 0 ? ms : 0;
  const h = Math.ceil(n / 3_600_000);
  return h <= 1 ? "in about an hour" : `in about ${h} hours`;
}

export function friendlyError(status: number, code: string, extra?: Record<string, unknown>): string {
  if (code === "signup_cooldown") return `Your last request was refused. You can ask again ${hours(extra?.retry_after_ms)}.`;
  if (code === "quota_exceeded") return quotaMessage(extra);
  const k = KNOWN[code];
  if (k) return k;
  if (status === 401 || status === 403) return "You are not signed in, or the session expired. Reload the page.";
  if (status >= 500 && status !== 503) return `Something went wrong on the server. Try again in a few minutes; if it stays, tell your administrator (${status}).`;
  if (status === 503) return "The server is not configured for this yet (" + code + ").";
  return `The server refused the request (${status} ${code}).`;
}
