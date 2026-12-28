import { HEALTH_COLUMNS, healthOf } from "./health";
import { revokeDevice, type DeviceCtx, type UserCtx } from "./auth";
import { acceptInvite } from "./invites";
import { HttpError, auditStmt, json, parseUlid, readJson, validName } from "./util";

const SIGNUP_MAX_OPEN = 50;
const SIGNUP_RETRY_MS = 24 * 3600 * 1000;

/** GET /app/api/session: who am I, and what may I do. Works for people without an account. */
export async function session(env: Env, u: UserCtx): Promise<Response> {
  // the first sign-in of an invited address makes its account (invites.ts); read again, as another tab may have been first
  if (!u.account) {
    await acceptInvite(env, u.email);
    const account = await env.DB.prepare(
      "SELECT a.id AS id, a.name AS name, a.primary_key_id AS primary_key_id, a.disabled_at AS disabled_at FROM identities i JOIN accounts a ON a.id = i.account_id WHERE i.email = ?1",
    )
      .bind(u.email)
      .first<{ id: string; name: string; primary_key_id: string | null; disabled_at: number | null }>();
    if (account) u = { ...u, signup: "none", account: { id: account.id, name: account.name, primary_key_id: account.primary_key_id, disabled: account.disabled_at !== null } };
  }
  // when a refused person may ask again, so that the page can say it instead of offering a button that fails
  let retryAt: number | undefined;
  if (u.signup === "denied") {
    const row = await env.DB.prepare("SELECT decided_at FROM signup_requests WHERE email = ?1").bind(u.email).first<{ decided_at: number | null }>();
    if (row?.decided_at) retryAt = row.decided_at + SIGNUP_RETRY_MS;
  }
  return json({
    email: u.email,
    account: u.account
      ? {
          id: u.account.id,
          name: u.account.name,
          primary_key_id: u.account.primary_key_id,
          has_key: u.account.primary_key_id !== null,
          disabled: u.account.disabled,
        }
      : null,
    is_admin: u.isAdmin,
    signup: u.signup,
    signup_retry_at: retryAt,
  });
}

/** POST /app/api/signup: ask the admins for an account. Rate limited. */
export async function signup(env: Env, u: UserCtx): Promise<Response> {
  if (u.account) throw new HttpError(409, "already_has_account");
  const now = Date.now();
  const row = await env.DB.prepare("SELECT status, decided_at FROM signup_requests WHERE email = ?1")
    .bind(u.email)
    .first<{ status: string; decided_at: number | null }>();
  if (row?.status === "pending") return json({ status: "pending" });
  if (row?.status === "denied" && row.decided_at !== null && now - row.decided_at < SIGNUP_RETRY_MS) {
    throw new HttpError(429, "signup_cooldown", { retry_after_ms: SIGNUP_RETRY_MS - (now - row.decided_at) });
  }
  // The open-request cap is checked inside the write, so concurrent requests cannot overshoot it.
  await env.DB.prepare(
    `INSERT INTO signup_requests (email, status, created_at)
     SELECT ?1, 'pending', ?2 WHERE (SELECT COUNT(*) FROM signup_requests WHERE status = 'pending') < ?3
     ON CONFLICT (email) DO UPDATE SET status = 'pending', created_at = excluded.created_at, decided_at = NULL, decided_by = NULL
       WHERE signup_requests.status != 'pending'`,
  )
    .bind(u.email, now, SIGNUP_MAX_OPEN)
    .run();
  const after = await env.DB.prepare("SELECT status FROM signup_requests WHERE email = ?1").bind(u.email).first<{ status: string }>();
  if (after?.status !== "pending") throw new HttpError(429, "too_many_signups");
  return json({ status: "pending" }, 201);
}

/** PATCH /app/api/account {name} */
export async function renameAccount(req: Request, env: Env, u: UserCtx, accountId: string): Promise<Response> {
  const body = await readJson(req);
  const name = validName(body.name, 64);
  await env.DB.batch([
    env.DB.prepare("UPDATE accounts SET name = ?1 WHERE id = ?2").bind(name, accountId),
    auditStmt(env, u.email, "account.rename", accountId, { name }),
  ]);
  return json({ id: accountId, name });
}

/** GET /app/api/devices */
export async function listDevices(env: Env, accountId: string): Promise<Response> {
  const { results } = await env.DB.prepare(
    `SELECT id, name, pubkey, created_at, last_seen_at, revoked_at, agent_version, agent_version_at,
            EXISTS (SELECT 1 FROM hardware_blocks b WHERE b.device_id = devices.id) AS blocked, ${HEALTH_COLUMNS} FROM devices
      WHERE account_id = ?1 ORDER BY created_at DESC LIMIT 500`,
  )
    .bind(accountId)
    .all();
  return json({
    devices: results.map(({ health, health_at, health_version, ...r }) => ({ ...r, blocked: r.blocked === 1, health: healthOf({ health, health_at, health_version, agent_version: r.agent_version } as Parameters<typeof healthOf>[0]) })),
  });
}

/**
 * PATCH .../devices/:did {name}: the owner renames a connected computer, signed in on the website or from one of the
 * account's computers. A foreign or removed id is a 404. The name is checked as at enrolment.
 */
export async function renameDevice(req: Request, env: Env, actor: string, accountId: string, did: string): Promise<Response> {
  parseUlid(did);
  const name = validName((await readJson(req)).name, 64);
  const r = await env.DB.prepare("UPDATE devices SET name = ?1 WHERE id = ?2 AND account_id = ?3 AND revoked_at IS NULL").bind(name, did, accountId).run();
  if ((r.meta.changes ?? 0) === 0) throw new HttpError(404, "device_not_found");
  await auditStmt(env, actor, "device.rename", did, { account_id: accountId }).run();
  return json({ ok: true, name });
}

/** DELETE /api/devices/me: a computer removes itself from its account (foxsync uninstall --forget). */
export async function leave(env: Env, dev: DeviceCtx): Promise<Response> {
  if (await revokeDevice(env, dev.id, dev.accountId)) await auditStmt(env, "device:" + dev.id, "device.leave", dev.id, { account_id: dev.accountId }).run();
  return json({ ok: true });
}

/** DELETE /app/api/devices/:did (own account only; a foreign id is a 404). */
export async function revokeOwnDevice(env: Env, u: UserCtx, accountId: string, did: string): Promise<Response> {
  parseUlid(did);
  if (!(await revokeDevice(env, did, accountId))) throw new HttpError(404, "device_not_found");
  await auditStmt(env, u.email, "device.revoke", did, { account_id: accountId }).run();
  return json({ ok: true });
}
