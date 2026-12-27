// The invitations' side of the mail queue (mailQueue.ts, DESIGN sections 98 and 100): the text, the address of the site
// that goes into it, and whether anything can be sent at all.
import { listWanted } from "./listConnection";
import { devBypassEnabled } from "./access";
import { readState } from "./inviteState";
import { mailRow, secretBox } from "./mail";
import { runMailQueue, type QueueRun, type QueuedInvite } from "./mailQueue";
import { hasSettingsKey, keyId } from "./secretbox";
import { HttpError } from "./util";

/**
 * The address of the site as the administrator who invites reached it. Only https, and only the host of the request
 * itself (never an Origin, Referer or forwarded header); plain http just for a local test server.
 */
export function inviteOrigin(env: Env, url: URL): string {
  if (url.protocol !== "https:" && !(devBypassEnabled(env) && ["localhost", "127.0.0.1"].includes(url.hostname))) throw new HttpError(400, "https_only");
  return `${url.protocol}//${url.host}`;
}

/** The cron has no request: the address is kept, written together with the invitations. */
export const rememberOrigin = (env: Env, origin: string) => env.DB.prepare("UPDATE invite_state SET origin = ?1 WHERE id = 1").bind(origin);

export async function mailReady(env: Env): Promise<boolean> {
  return hasSettingsKey(env) && (await mailRow(env)) !== null;
}

/** Why nothing is sent until somebody changes something, or null. */
export async function queueStopped(env: Env): Promise<string | null> {
  const row = await mailRow(env);
  if (!row) return null;
  if (row.queue_error !== null) return row.queue_error;
  if (!hasSettingsKey(env)) return "no_settings_key";
  try {
    return secretBox(row).split(".")[1] === (await keyId(env, "smtp")) ? null : "settings_key_changed";
  } catch (e) {
    if (e instanceof HttpError) return e.code;
    throw e;
  }
}

/**
 * Only the address the mail goes to is printed: a second one could be written to look like a link to another site.
 */
export function compose(origin: string, row: QueuedInvite, whoToAsk = ""): { subject: string; text: string } {
  const from = row.created_by.replace(/^device:/, "");
  const until = new Date(row.expires_at).toLocaleDateString("en-GB", { day: "numeric", month: "long", year: "numeric", timeZone: "UTC" });
  return {
    subject: "Your invitation to foxsync",
    text:
      `${from} invites you to foxsync, which keeps your browser profiles the same on your computers.\n\n` +
      `Open ${origin}/app/ and sign in with this address:\n${row.email}\n\n` +
      `The invitation is valid until ${until}. If you do not know the sender, ignore this mail.\n` +
      (whoToAsk === "" ? "" : `\nQuestions? Ask ${whoToAsk}${/[.!?]$/.test(whoToAsk) ? "" : "."}\n`),
  };
}

/** Sends what waits. No mail goes to an address that is not on the login list yet: the person would be refused. */
export async function runInviteMail(env: Env, until: number): Promise<QueueRun> {
  const { origin } = await readState(env);
  if (origin === null) return { waiting: 0, sent: 0, failed: 0, next_at: null, stopped: null };
  const whoToAsk = (await mailRow(env))?.who_to_ask ?? "";
  const out = await runMailQueue(env, until, (row) => compose(origin, row, whoToAsk), { waitForList: await listWanted(env) });
  out.stopped ??= await queueStopped(env);
  if (out.stopped !== null || !(await mailReady(env))) out.next_at = null;
  return out;
}
