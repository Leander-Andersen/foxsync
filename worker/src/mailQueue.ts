// The mail queue over the invitations (invites.mail_state: queued -> sending -> sent or failed; DESIGN section 98).
// Whoever wants a mail sent sets mail_state 'queued', mail_tries 0, mail_next_at NULL; the text comes from `compose`.
//
// No mail twice: a row is claimed by one statement, only one runner holds the lease, and each answer of the server is
// written down before the next mail is sent. It cannot be guaranteed when the Worker stops, or the connection breaks,
// after the server has taken a mail and before that is written down: the server has it and we do not know, so it is
// sent again (after 10 minutes at the earliest).
import { mailRow, mailTransport, serverOf, errorText, type MailRow } from "./mail";
import { MAX_PER_CONNECTION, deliver, type Outgoing, type SendResult, type Server } from "./smtp";
import { HttpError } from "./util";

export interface QueuedInvite {
  email: string;
  name: string | null;
  /** the second address the person may sign in with */
  alias: string | null;
  created_by: string;
  expires_at: number;
  mail_tries: number;
}
export type Compose = (row: QueuedInvite) => Omit<Outgoing, "to">;

/** After the first, second and third try that failed for the moment; the fourth is the last. */
export const RETRY_PAUSES_MS = [10 * 60_000, 60 * 60_000, 6 * 60 * 60_000];
export const MAX_TRIES = RETRY_PAUSES_MS.length + 1;
export const STALE_MS = 10 * 60_000;
const LEASE_MS = 120_000;
const MIN_LEFT_MS = 5000;
const WINDOWS = [
  ["per_minute", 60_000],
  ["per_hour", 3_600_000],
  ["per_day", 86_400_000],
] as const;

export interface QueueRun {
  waiting: number;
  sent: number;
  failed: number;
  /** when it is worth running again; null: nothing waits */
  next_at: number | null;
  /** why nothing is sent until the settings are changed or a test works */
  stopped: string | null;
}

/** How many may go now, and if none, how long the fullest window is. Every try counts, sent or not. */
async function room(env: Env, row: MailRow, now: number): Promise<{ n: number; wait: number }> {
  let n = MAX_PER_CONNECTION;
  let wait = 0;
  for (const [field, ms] of WINDOWS) {
    const used = await env.DB.prepare("SELECT COUNT(*) AS n FROM invites WHERE max(coalesce(sent_at, 0), coalesce(claimed_at, 0)) > ?1")
      .bind(now - ms)
      .first<{ n: number }>();
    const left = row[field] - (used?.n ?? 0);
    if (left <= 0) wait = ms;
    n = Math.min(n, Math.max(left, 0));
  }
  return { n, wait };
}

async function claim(env: Env, n: number, now: number, waitForList: boolean): Promise<QueuedInvite[]> {
  const { results } = await env.DB.prepare(
    `UPDATE invites SET mail_state = 'sending', claimed_at = ?1, mail_tries = mail_tries + 1
     WHERE email IN (
       SELECT email FROM invites
       WHERE ((mail_state = 'queued' AND (mail_next_at IS NULL OR mail_next_at <= ?1)) OR (mail_state = 'sending' AND claimed_at <= ?2))
         AND withdrawn_at IS NULL AND used_at IS NULL AND expires_at > ?1 AND (?3 = 0 OR list_state NOT IN ('pending', 'failed'))
       ORDER BY mail_next_at, created_at, email LIMIT ?4)
     RETURNING email, name, alias, created_by, expires_at, mail_tries`,
  )
    .bind(now, now - STALE_MS, waitForList ? 1 : 0, n)
    .all<QueuedInvite>();
  return results;
}

/** Writes down what became of one claimed mail. */
async function settle(env: Env, inv: QueuedInvite, claimedAt: number, r: SendResult): Promise<"sent" | "failed" | "stopped" | "later"> {
  const now = Date.now();
  // only the claim made here: an invitation sent again or withdrawn meanwhile is left alone
  const update = (set: string, ...binds: unknown[]) =>
    env.DB.prepare(`UPDATE invites SET ${set} WHERE email = ?1 AND mail_state = 'sending' AND claimed_at = ?2`).bind(inv.email, claimedAt, ...binds);
  const giveBack = () => update("mail_state = 'queued', mail_tries = mail_tries - 1, claimed_at = NULL");
  if (r.ok) {
    await update("mail_state = 'sent', sent_at = ?3, mail_next_at = NULL, mail_error = NULL", now).run();
    return "sent";
  }
  if (r.untried) {
    await giveBack().run();
    return "later";
  }
  const why = errorText(r.error!, r.code);
  const forGood = r.code === undefined || r.code >= 500;
  if (forGood && (r.error === "login" || r.error === "sender_refused")) {
    // every further mail would be refused too, and many wrong sign-ins lock a mailbox
    await env.DB.batch([giveBack(), env.DB.prepare("UPDATE mail_settings SET queue_error = ?1 WHERE id = 1").bind(why)]);
    return "stopped";
  }
  if ((r.error === "recipient_refused" && forGood) || inv.mail_tries >= MAX_TRIES) {
    await update("mail_state = 'failed', mail_next_at = NULL, mail_error = ?3", why).run();
    return "failed";
  }
  await update("mail_state = 'queued', mail_next_at = ?3, mail_error = ?4", now + RETRY_PAUSES_MS[inv.mail_tries - 1]!, why).run();
  return "later";
}

/**
 * Sends what waits, until `until` at the latest. Called by the job (jobs.ts) and by a page that drives it.
 * `waitForList`: hold back mails for addresses that are not yet on the login list.
 */
export async function runMailQueue(env: Env, until: number, compose: Compose, o: { waitForList?: boolean } = {}): Promise<QueueRun> {
  const out: QueueRun = { waiting: 0, sent: 0, failed: 0, next_at: null, stopped: null };
  if (!(await env.DB.prepare("SELECT 1 AS x FROM invites WHERE mail_state IN ('queued','sending') LIMIT 1").first())) return out;
  let limitWait = 0;
  const lease = Date.now() + LEASE_MS;
  const leased = await env.DB.prepare(
    "UPDATE mail_settings SET lease_until = ?1 WHERE id = 1 AND queue_error IS NULL AND (lease_until IS NULL OR lease_until < ?2) RETURNING id",
  )
    .bind(lease, Date.now())
    .first();
  if (leased) {
    try {
      limitWait = await work(env, until, compose, o.waitForList === true, out);
    } finally {
      await env.DB.prepare("UPDATE mail_settings SET lease_until = NULL WHERE id = 1 AND lease_until = ?1").bind(lease).run();
    }
  }
  const left = await env.DB.prepare(
    `SELECT COUNT(*) AS n, MIN(COALESCE(mail_next_at, 0)) AS next FROM invites
     WHERE mail_state IN ('queued','sending') AND withdrawn_at IS NULL AND used_at IS NULL AND expires_at > ?1`,
  )
    .bind(Date.now())
    .first<{ n: number; next: number | null }>();
  out.waiting = left?.n ?? 0;
  out.stopped ??= (await mailRow(env))?.queue_error ?? null;
  if (out.waiting > 0 && out.stopped === null) out.next_at = Math.max(Date.now() + limitWait, left?.next ?? 0);
  return out;
}

async function work(env: Env, until: number, compose: Compose, waitForList: boolean, out: QueueRun): Promise<number> {
  const row = await mailRow(env);
  if (!row) return 0;
  let server: Server;
  try {
    server = await serverOf(env, row);
  } catch (e) {
    if (!(e instanceof HttpError)) throw e;
    out.stopped = e.code;
    return 0;
  }
  const start = Date.now();
  await env.DB.batch([
    // whose last try was interrupted: it gets no other
    env.DB.prepare("UPDATE invites SET mail_state = 'failed', mail_next_at = NULL, mail_error = 'interrupted' WHERE mail_state = 'sending' AND claimed_at <= ?1 AND mail_tries >= ?2").bind(
      start - STALE_MS,
      MAX_TRIES,
    ),
    // nothing to send any more
    env.DB.prepare(
      "UPDATE invites SET mail_state = 'none', mail_next_at = NULL WHERE mail_state IN ('queued','sending') AND (claimed_at IS NULL OR claimed_at <= ?1) AND (withdrawn_at IS NOT NULL OR used_at IS NOT NULL OR expires_at <= ?2)",
    ).bind(start - STALE_MS, start),
  ]);
  while (until - Date.now() > MIN_LEFT_MS) {
    const now = Date.now();
    const { n, wait } = await room(env, row, now);
    if (n === 0) return wait;
    const claimed = await claim(env, n, now, waitForList);
    if (claimed.length === 0) break;
    let stopped = false;
    const { failure } = await deliver(
      mailTransport(),
      server,
      claimed.map((c) => ({ to: c.email, ...compose(c) })),
      {
        until,
        onResult: async (i, r) => {
          const what = await settle(env, claimed[i]!, now, r);
          if (what === "sent") out.sent++;
          if (what === "failed") out.failed++;
          if (what === "stopped") stopped = true;
        },
      },
    );
    // a server that just failed is not asked again in this run
    if (failure || stopped) break;
  }
  return 0;
}
