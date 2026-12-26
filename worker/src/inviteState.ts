// The one row of invite_state, and what "open" means for an invitation. Shared by invites.ts, inviteQueue.ts and
// accessList.ts.
import { bootstrapAdmins } from "./auth";

/** An invitation that can still be used; `now` is the number of the bound parameter that holds the time. */
export const openSql = (now: number) => `used_at IS NULL AND withdrawn_at IS NULL AND expires_at > ?${now}`;

export interface InviteState {
  origin: string | null;
  mail_stop: string | null;
  mail_stop_at: number | null;
  list_error: string | null;
  list_next_at: number | null;
  list_used: number | null;
  list_missing: number | null;
  list_checked_at: number | null;
}

export const readState = async (env: Env): Promise<InviteState> =>
  (await env.DB.prepare("SELECT * FROM invite_state WHERE id = 1").first<InviteState>())!;

/** Only one runner per job: true when the lease is now ours, for two minutes. */
export async function takeLease(env: Env, col: "mail_lease" | "list_lease", until: number): Promise<boolean> {
  const r = await env.DB.prepare(`UPDATE invite_state SET ${col} = ?1 WHERE id = 1 AND (${col} IS NULL OR ${col} < ?2) RETURNING id`)
    .bind(until, Date.now())
    .first();
  return r !== null;
}

export async function dropLease(env: Env, col: "mail_lease" | "list_lease", until: number): Promise<void> {
  await env.DB.prepare(`UPDATE invite_state SET ${col} = NULL WHERE id = 1 AND ${col} = ?1`).bind(until).run();
}

/** Every administrator's address: the fixed ones and the ones in the database. */
export async function adminAddresses(env: Env): Promise<Set<string>> {
  const out = bootstrapAdmins(env);
  for (const r of (await env.DB.prepare("SELECT email FROM admins").all<{ email: string }>()).results) out.add(r.email);
  return out;
}

/**
 * Who belongs on the login list: everybody with an account (not one being deleted), every administrator and every open
 * invitation. Nothing in this set is ever taken off the list.
 */
export async function wantedAddresses(env: Env): Promise<Set<string>> {
  const out = await adminAddresses(env);
  const { results } = await env.DB.prepare(
    `SELECT i.email AS email FROM identities i JOIN accounts a ON a.id = i.account_id WHERE a.deleting_at IS NULL
     UNION SELECT email FROM invites WHERE ${openSql(1)}
     UNION SELECT alias FROM invites WHERE alias IS NOT NULL AND ${openSql(1)}`,
  )
    .bind(Date.now())
    .all<{ email: string }>();
  for (const r of results) out.add(r.email);
  return out;
}
