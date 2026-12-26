// The queue of invitation mails (DESIGN section 100): invites.mail_state goes queued -> sending -> sent or failed.
// A slice of at most 10 is claimed, sent over one connection and written down. A Worker that stops in between sends
// that slice again after 10 minutes: a second mail is possible and harmless (nothing in it is a secret).
import { listConfig } from "./accessList";
import { dropLease, openSql, readState, takeLease, type InviteState } from "./inviteState";
import { sendMail, type SendMail } from "./mailSender";
import { hasSettingsKey } from "./secretbox";

export const SLICE = 10;
/** After the first, second and third try that failed for the moment; the fourth is the last. */
export const RETRY_PAUSES_MS = [10 * 60_000, 60 * 60_000, 6 * 60 * 60_000];
export const MAX_TRIES = RETRY_PAUSES_MS.length + 1;
export const STALE_MS = 10 * 60_000;
const MIN_LEFT_MS = 5000;

let send: SendMail = sendMail;
/** Tests only (null: the real one again). */
export function setSenderForTests(s: SendMail | null): void {
  send = s ?? sendMail;
}

type Settings = { per_minute: number; per_hour?: number; per_day: number; updated_at: number; last_test_at: number | null; last_test_error: string | null };
const mailSettings = (env: Env) => env.DB.prepare("SELECT * FROM mail_settings WHERE id = 1").first<Settings>();

export async function mailReady(env: Env): Promise<boolean> {
  return hasSettingsKey(env) && (await mailSettings(env)) !== null;
}

/** Why the queue stands still, or null. Saving the mail settings or a test mail that worked starts it again. */
export function mailStopped(state: InviteState, settings: Settings | null): string | null {
  if (state.mail_stop === null) return null;
  const at = state.mail_stop_at ?? 0;
  if (settings && (settings.updated_at > at || ((settings.last_test_at ?? 0) > at && settings.last_test_error === null))) return null;
  return state.mail_stop;
}

export const queueStopped = async (env: Env) => mailStopped(await readState(env), await mailSettings(env));

interface Claimed {
  email: string;
  alias: string | null;
  created_by: string;
  expires_at: number;
  mail_tries: number;
}

export function compose(origin: string, row: Claimed): { to: string; subject: string; text: string } {
  const from = row.created_by.replace(/^device:/, "");
  const until = new Date(row.expires_at).toLocaleDateString("en-GB", { day: "numeric", month: "long", year: "numeric", timeZone: "UTC" });
  const who = row.alias ? `${row.email} (or ${row.alias})` : row.email;
  return {
    to: row.email,
    subject: "Your invitation to foxsync",
    text:
      `${from} invites you to foxsync, which keeps your browser profiles the same on your computers.\n\n` +
      `Open ${origin}/app/ and sign in with this address:\n${who}\n\n` +
      `The invitation is valid until ${until}. If you do not know the sender, ignore this mail.\n`,
  };
}

/** How many may go now; every try counts, sent or not. */
async function room(env: Env, s: Settings): Promise<{ n: number; wait: number }> {
  let n = SLICE;
  let wait = 0;
  const windows: [number | undefined, number][] = [
    [s.per_minute, 60_000],
    [s.per_hour, 3_600_000],
    [s.per_day, 86_400_000],
  ];
  for (const [max, ms] of windows) {
    if (max === undefined) continue;
    const used = await env.DB.prepare("SELECT COUNT(*) AS n FROM invites WHERE max(coalesce(sent_at, 0), coalesce(claimed_at, 0)) > ?1")
      .bind(Date.now() - ms)
      .first<{ n: number }>();
    const left = Math.max(max - used!.n, 0);
    if (left === 0) wait = ms;
    n = Math.min(n, left);
  }
  return { n, wait };
}

// every further mail would fail the same way, and many wrong sign-ins lock a mailbox
const STOPS = ["not_configured", "no_settings_key", "invalid_settings_key", "settings_key_changed", "invalid_box", "no_starttls"];

export interface QueueRun {
  waiting: number;
  sent: number;
  failed: number;
  /** when it is worth running again; null: nothing waits, or nothing will happen by itself */
  next_at: number | null;
  stopped: string | null;
}

/** One claimed slice. False: nothing more to do in this run. */
async function slice(env: Env, origin: string, n: number, out: QueueRun): Promise<boolean> {
  const now = Date.now();
  // no mail while the address is not on the login list yet: the person would click and be refused
  const { results } = await env.DB.prepare(
    `UPDATE invites SET mail_state = 'sending', claimed_at = ?1, mail_tries = mail_tries + 1
     WHERE email IN (
       SELECT email FROM invites
       WHERE ((mail_state = 'queued' AND coalesce(mail_next_at, 0) <= ?1) OR (mail_state = 'sending' AND claimed_at <= ?2))
         AND ${openSql(1)} AND (?3 = 0 OR list_state <> 'pending')
       ORDER BY mail_next_at, created_at, email LIMIT ?4)
     RETURNING email, alias, created_by, expires_at, mail_tries`,
  )
    .bind(now, now - STALE_MS, listConfig(env) ? 1 : 0, n)
    .all<Claimed>();
  if (results.length === 0) return false;

  let answers: Awaited<ReturnType<SendMail>>;
  try {
    answers = await send(env, results.map((r) => compose(origin, r)));
  } catch (e) {
    console.error("sending mail failed", e instanceof Error ? e.name : typeof e);
    answers = [];
  }
  let stop: string | null = null;
  let good = true;
  const writes = results.map((row, i) => {
    const a: Awaited<ReturnType<SendMail>>[number] = answers[i] ?? { to: row.email, ok: false, error: "protocol" };
    // only the claim made here: an invitation sent again or withdrawn meanwhile is left alone
    const update = (set: string, ...binds: unknown[]) =>
      env.DB.prepare(`UPDATE invites SET ${set} WHERE email = ?1 AND mail_state = 'sending' AND claimed_at = ?2`).bind(row.email, now, ...binds);
    if (a.ok) {
      out.sent++;
      return update("mail_state = 'sent', sent_at = ?3, mail_next_at = NULL, mail_error = NULL", Date.now());
    }
    good = false;
    const error = a.error ?? "protocol";
    const why = a.code === undefined ? error : `${error}:${a.code}`;
    const forGood = a.code === undefined || a.code >= 500;
    if (STOPS.includes(error) || (forGood && (error === "login" || error === "sender_refused"))) {
      stop = why;
      return update("mail_state = 'queued', mail_tries = mail_tries - 1, claimed_at = NULL");
    }
    if ((error === "recipient_refused" && forGood) || row.mail_tries >= MAX_TRIES) {
      out.failed++;
      return update("mail_state = 'failed', mail_next_at = NULL, mail_error = ?3", why);
    }
    return update("mail_state = 'queued', mail_next_at = ?3, mail_error = ?4", Date.now() + RETRY_PAUSES_MS[row.mail_tries - 1]!, why);
  });
  if (stop !== null) writes.push(env.DB.prepare("UPDATE invite_state SET mail_stop = ?1, mail_stop_at = ?2 WHERE id = 1").bind(stop, Date.now()));
  await env.DB.batch(writes);
  // a server that just failed is not asked again in this run; one refused address is no failure of the server
  return stop === null && (good || answers.some((a) => a.ok));
}

/** Sends what waits, slice by slice until `until`; `slices` limits a run that a page drives. */
export async function runMail(env: Env, until: number, slices = Infinity): Promise<QueueRun> {
  const out: QueueRun = { waiting: 0, sent: 0, failed: 0, next_at: null, stopped: null };
  if (!(await env.DB.prepare("SELECT 1 AS x FROM invites WHERE mail_state IN ('queued','sending') LIMIT 1").first())) return out;
  const start = Date.now();
  await env.DB.batch([
    // the last try was interrupted: there is no other
    env.DB.prepare("UPDATE invites SET mail_state = 'failed', mail_next_at = NULL, mail_error = 'interrupted' WHERE mail_state = 'sending' AND claimed_at <= ?1 AND mail_tries >= ?2").bind(
      start - STALE_MS,
      MAX_TRIES,
    ),
    // nothing to send any more
    env.DB.prepare(
      `UPDATE invites SET mail_state = 'none', mail_next_at = NULL
       WHERE mail_state IN ('queued','sending') AND (claimed_at IS NULL OR claimed_at <= ?1) AND NOT (${openSql(2)})`,
    ).bind(start - STALE_MS, start),
  ]);
  let limitWait = 0;
  const lease = start + 120_000;
  if (await takeLease(env, "mail_lease", lease)) {
    try {
      const state = await readState(env);
      const settings = await mailSettings(env);
      if (settings && state.origin && mailStopped(state, settings) === null) {
        if (state.mail_stop !== null) await env.DB.prepare("UPDATE invite_state SET mail_stop = NULL WHERE id = 1").run();
        for (let i = 0; i < slices && until - Date.now() > MIN_LEFT_MS; i++) {
          const { n, wait } = await room(env, settings);
          if (n === 0) {
            limitWait = wait;
            break;
          }
          if (!(await slice(env, state.origin, n, out))) break;
        }
      }
    } finally {
      await dropLease(env, "mail_lease", lease);
    }
  }
  const left = await env.DB.prepare(
    `SELECT COUNT(*) AS n, MIN(coalesce(mail_next_at, 0)) AS next FROM invites WHERE mail_state IN ('queued','sending') AND ${openSql(1)}`,
  )
    .bind(Date.now())
    .first<{ n: number; next: number | null }>();
  out.waiting = left?.n ?? 0;
  out.stopped = await queueStopped(env);
  if (out.waiting > 0 && out.stopped === null && (await mailReady(env))) out.next_at = Math.max(Date.now() + limitWait, left?.next ?? 0);
  return out;
}
