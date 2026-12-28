// The mailed one-time code that deleting one's own account asks for (design section 117): a signed-in browser is not
// enough, because Access can renew a sign-in without the person. Only a keyed hash of the code is stored.
import { mailReady } from "./inviteMail";
import { sendMail } from "./mail";
import { countSend } from "./mailQueue";
import { mac } from "./secretbox";
import { HttpError, ctEqual } from "./util";

export const CODE_MS = 10 * 60_000;
export const CODE_TRIES = 5;
export const CODES_PER_HOUR = 3;
const HOUR = 3600_000;
const DIGITS = 8;

export function newCode(): string {
  // the largest multiple of 10^8 below 2^32: no number is likelier than another
  const max = 4_200_000_000;
  const n = new Uint32Array(1);
  do crypto.getRandomValues(n);
  while (n[0]! >= max);
  return String(n[0]! % 10 ** DIGITS).padStart(DIGITS, "0");
}

/** Bound to the account and to this one purpose. */
const hashOf = async (env: Env, accountId: string, code: string) => (await mac(env, "selfdelete", JSON.stringify(["delete-own-account", accountId, code]))).hex;

/** Mails a new code, which replaces an earlier one, to the address the person is signed in with. */
export async function mailCode(env: Env, accountId: string, to: string, now = Date.now()): Promise<void> {
  if (!(await mailReady(env))) throw new HttpError(409, "self_delete_no_mail");
  const code = newCode();
  const hash = await hashOf(env, accountId, code);
  const recent = "(SELECT value FROM json_each(self_delete_codes.sent) WHERE value > ?5)";
  // the limit is part of the write, so that requests at once cannot all pass
  const r = await env.DB.prepare(
    `INSERT INTO self_delete_codes (account_id, hash, expires_at, tries, sent, created_at) VALUES (?1, ?2, ?3, 0, json_array(?4), ?4)
     ON CONFLICT (account_id) DO UPDATE SET hash = ?2, expires_at = ?3, tries = 0, created_at = ?4,
       sent = (SELECT json_group_array(value) FROM (SELECT value FROM json_each(self_delete_codes.sent) WHERE value > ?5 UNION ALL SELECT ?4))
     WHERE (SELECT COUNT(*) FROM ${recent}) < ?6`,
  )
    .bind(accountId, hash, now + CODE_MS, now, now - HOUR, CODES_PER_HOUR)
    .run();
  if (r.meta.changes !== 1) throw new HttpError(429, "self_delete_code_limit", { retry_after: 3600 });
  const [sent] = await sendMail(env, [
    {
      to,
      subject: "Your code to delete your foxsync account",
      text:
        `Somebody signed in as ${to} asked to delete this foxsync account and all its data.\n\n` +
        `The code to confirm it is: ${code}\n\n` +
        `It works once, for 10 minutes. Nothing happens if you ignore this mail.\n` +
        `If you did not ask for it, tell the administrator of your server: somebody can use your sign-in.\n`,
    },
  ]);
  if (!sent!.ok) throw new HttpError(502, "self_delete_mail_failed");
  await countSend(env, now).run();
}

/** Uses up the code, or refuses. Each call counts as a try; the fifth wrong one ends the code. */
export async function useCode(env: Env, accountId: string, code: unknown, now = Date.now()): Promise<void> {
  if (!(await mailReady(env))) throw new HttpError(409, "self_delete_no_mail");
  if (typeof code !== "string" || code.length > 64 || !code.trim()) throw new HttpError(409, "code_required");
  const hash = await hashOf(env, accountId, code.replace(/\s/g, ""));
  const row = await env.DB.prepare(
    "UPDATE self_delete_codes SET tries = tries + 1 WHERE account_id = ?1 AND hash IS NOT NULL AND expires_at > ?2 AND tries < ?3 RETURNING hash, tries",
  )
    .bind(accountId, now, CODE_TRIES)
    .first<{ hash: string; tries: number }>();
  if (!row) throw new HttpError(409, "code_expired");
  if (!ctEqual(hash, row.hash)) {
    if (row.tries >= CODE_TRIES) await env.DB.prepare("UPDATE self_delete_codes SET hash = NULL WHERE account_id = ?1").bind(accountId).run();
    throw new HttpError(409, row.tries >= CODE_TRIES ? "code_expired" : "code_wrong");
  }
  // of two requests with the right code, one gets it
  const used = await env.DB.prepare("UPDATE self_delete_codes SET hash = NULL WHERE account_id = ?1 AND hash = ?2").bind(accountId, row.hash).run();
  if (used.meta.changes !== 1) throw new HttpError(409, "code_expired");
}
