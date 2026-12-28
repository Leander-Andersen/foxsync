import { verifyAccess } from "./access";
import { forgetDevice } from "./diag/store";
import { recordAgentVersion, versionFromUserAgent } from "./target";
import { HttpError, ctEqual, sha256hex, tryNormalizeEmail } from "./util";

const LAST_SEEN_THROTTLE_MS = 60_000;
const LAST_LOGIN_THROTTLE_MS = 5 * 60_000;

// ---- device scope: bearer token -> device -> account ----

export interface DeviceCtx {
  id: string;
  name: string;
  accountId: string;
  /** the version the agent names in its User-Agent ("foxsync-agent/<version>"); null = none or unknown */
  agentVersion?: string | null;
  /** the administrator's per-account channel override (null = follow the server's channel) */
  updateChannel?: "main" | "beta" | null;
}

export async function authDevice(req: Request, env: Env, ctx?: Pick<ExecutionContext, "waitUntil">): Promise<DeviceCtx> {
  const m = /^Bearer (fsa_[A-Za-z0-9_-]{43})$/.exec(req.headers.get("authorization") ?? "");
  if (!m) throw new HttpError(401, "unauthorized");
  const hash = await sha256hex(m[1]!);
  const row = await env.DB.prepare(
    `SELECT t.token_hash AS token_hash, d.id AS id, d.name AS name, d.account_id AS account_id, a.disabled_at AS disabled_at, a.update_channel AS update_channel,
            d.last_seen_at AS last_seen_at, d.agent_version AS agent_version, d.agent_version_at AS agent_version_at
       FROM access_tokens t
       JOIN devices d ON d.id = t.device_id
       LEFT JOIN accounts a ON a.id = d.account_id
      WHERE t.token_hash = ?1 AND t.expires_at > ?2 AND d.revoked_at IS NULL`,
  )
    .bind(hash, Date.now())
    .first<{ token_hash: string; id: string; name: string; account_id: string | null; disabled_at: number | null; update_channel: string | null; last_seen_at: number | null; agent_version: string | null; agent_version_at: number | null }>();
  if (!row || !ctEqual(row.token_hash, hash) || !row.account_id) throw new HttpError(401, "unauthorized");
  if (row.disabled_at !== null) throw new HttpError(403, "account_disabled");
  // last_seen_at and the version, written at most once a minute per device and after the answer: the request does not
  // wait for them. A changed version is written at once, since it decides what this computer is told to run.
  const now = Date.now();
  const ua = req.headers.get("user-agent");
  const version = versionFromUserAgent(ua);
  const changed = version !== null && version !== row.agent_version;
  const stale = (at: number | null) => at === null || at < now - LAST_SEEN_THROTTLE_MS;
  if (changed || stale(row.last_seen_at) || (version !== null && stale(row.agent_version_at))) {
    const write = async () => {
      await env.DB.prepare("UPDATE devices SET last_seen_at = ?1 WHERE id = ?2 AND (last_seen_at IS NULL OR last_seen_at < ?3)")
        .bind(now, row.id, now - LAST_SEEN_THROTTLE_MS)
        .run();
      await recordAgentVersion(env, row.id, ua, now);
    };
    if (changed || !ctx) await write();
    else ctx.waitUntil(write().catch((e) => console.error("last_seen write failed", e instanceof Error ? e.name : typeof e)));
  }
  return { id: row.id, name: row.name, accountId: row.account_id, agentVersion: version, updateChannel: row.update_channel === "main" || row.update_channel === "beta" ? row.update_channel : null };
}

/** What revoking a computer writes; the first statement changes a row when it was not revoked yet. */
export function revokeStmts(env: Env, deviceId: string, now: number): D1PreparedStatement[] {
  return [
    env.DB.prepare("UPDATE devices SET revoked_at = ?1 WHERE id = ?2 AND revoked_at IS NULL").bind(now, deviceId),
    env.DB.prepare("DELETE FROM access_tokens WHERE device_id = ?1").bind(deviceId),
    env.DB.prepare("DELETE FROM refresh_tokens WHERE device_id = ?1").bind(deviceId),
  ];
}

/**
 * Revoke a device: mark it revoked and drop all its tokens. With `accountId` the device must belong to
 * that account (a foreign id behaves like an unknown one).
 */
export async function revokeDevice(env: Env, deviceId: string, accountId?: string): Promise<boolean> {
  if (accountId !== undefined) {
    const own = await env.DB.prepare("SELECT 1 AS x FROM devices WHERE id = ?1 AND account_id = ?2").bind(deviceId, accountId).first();
    if (!own) return false;
  }
  const [upd] = await env.DB.batch(revokeStmts(env, deviceId, Date.now()));
  await forgetDevice(env, deviceId); // the diagnostics of a removed computer go with it
  return (upd?.meta.changes ?? 0) > 0;
}

// ---- user scope: Access JWT -> email -> identity -> account ----

export interface AccountInfo {
  id: string;
  name: string;
  primary_key_id: string | null;
  disabled: boolean;
}

/**
 * Who does an administrator's action, so that the website's route and the CLI's route call the same function.
 * `label` goes into the audit log: the address on the website, `device:<address>` from a computer (requireAdminDevice
 * returns the address).
 */
export type Actor = { label: string; email: string };

export interface UserCtx {
  email: string;
  account: AccountInfo | null;
  isAdmin: boolean;
  signup: "none" | "pending" | "denied";
}

export function bootstrapAdmins(env: Env): Set<string> {
  const out = new Set<string>();
  for (const part of (env.BOOTSTRAP_ADMINS ?? "").split(",")) {
    const e = tryNormalizeEmail(part);
    if (e) out.add(e);
  }
  return out;
}

/** Resolve the caller. Never throws for "no account": callers decide (session vs user routes). */
export async function resolveUser(req: Request, env: Env): Promise<UserCtx> {
  const id = await verifyAccess(req, env);
  const now = Date.now();
  const row = await env.DB.prepare(
    `SELECT a.id AS id, a.name AS name, a.primary_key_id AS primary_key_id, a.disabled_at AS disabled_at, i.last_login_at AS last_login_at,
            EXISTS (SELECT 1 FROM admins m WHERE m.email = ?1) AS admin
       FROM identities i JOIN accounts a ON a.id = i.account_id WHERE i.email = ?1`,
  )
    .bind(id.email)
    .first<{ id: string; name: string; primary_key_id: string | null; disabled_at: number | null; last_login_at: number | null; admin: number }>();
  let signup: UserCtx["signup"] = "none";
  if (row && (row.last_login_at === null || row.last_login_at < now - LAST_LOGIN_THROTTLE_MS)) {
    await env.DB.prepare(
      "UPDATE identities SET last_login_at = ?1, sub = ?2 WHERE email = ?3 AND (last_login_at IS NULL OR last_login_at < ?4)",
    )
      .bind(now, id.sub, id.email, now - LAST_LOGIN_THROTTLE_MS)
      .run();
  } else if (!row) {
    const s = await env.DB.prepare("SELECT status FROM signup_requests WHERE email = ?1").bind(id.email).first<{ status: string }>();
    if (s?.status === "pending" || s?.status === "denied") signup = s.status;
  }
  let isAdmin = bootstrapAdmins(env).has(id.email);
  if (!isAdmin) {
    isAdmin = row ? row.admin === 1 : (await env.DB.prepare("SELECT 1 AS x FROM admins WHERE email = ?1").bind(id.email).first()) !== null;
  }
  return {
    email: id.email,
    account: row ? { id: row.id, name: row.name, primary_key_id: row.primary_key_id, disabled: row.disabled_at !== null } : null,
    isAdmin,
    signup,
  };
}

/** For /app/api routes that act inside the caller's account. */
export function requireAccount(u: UserCtx): AccountInfo {
  if (!u.account) throw new HttpError(403, "no_account", { signup: u.signup });
  if (u.account.disabled) throw new HttpError(403, "account_disabled");
  return u.account;
}

export function requireAdminUser(u: UserCtx): void {
  if (!u.isAdmin) throw new HttpError(403, "forbidden");
}
