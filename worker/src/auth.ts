import { HttpError, ctEqual, sha256hex } from "./util";

const LAST_SEEN_THROTTLE_MS = 60_000;

export interface DeviceCtx {
  id: string;
  name: string;
}

export async function authDevice(req: Request, env: Env): Promise<DeviceCtx> {
  const m = /^Bearer (fsa_[A-Za-z0-9_-]{43})$/.exec(req.headers.get("authorization") ?? "");
  if (!m) throw new HttpError(401, "unauthorized");
  const hash = await sha256hex(m[1]!);
  const row = await env.DB.prepare(
    `SELECT t.token_hash AS token_hash, d.id AS id, d.name AS name
       FROM access_tokens t JOIN devices d ON d.id = t.device_id
      WHERE t.token_hash = ?1 AND t.expires_at > ?2 AND d.revoked_at IS NULL`,
  )
    .bind(hash, Date.now())
    .first<{ token_hash: string; id: string; name: string }>();
  if (!row || !ctEqual(row.token_hash, hash)) throw new HttpError(401, "unauthorized");
  // last_seen_at, written at most once a minute per device (the WHERE clause makes it a no-op otherwise)
  const now = Date.now();
  await env.DB.prepare("UPDATE devices SET last_seen_at = ?1 WHERE id = ?2 AND (last_seen_at IS NULL OR last_seen_at < ?3)")
    .bind(now, row.id, now - LAST_SEEN_THROTTLE_MS)
    .run();
  return { id: row.id, name: row.name };
}

/** Revoke a device: mark it revoked and drop all its tokens. */
export async function revokeDevice(env: Env, deviceId: string): Promise<boolean> {
  const now = Date.now();
  const [upd] = await env.DB.batch([
    env.DB.prepare("UPDATE devices SET revoked_at = ?1 WHERE id = ?2 AND revoked_at IS NULL").bind(now, deviceId),
    env.DB.prepare("DELETE FROM access_tokens WHERE device_id = ?1").bind(deviceId),
    env.DB.prepare("DELETE FROM refresh_tokens WHERE device_id = ?1").bind(deviceId),
  ]);
  return (upd?.meta.changes ?? 0) > 0;
}
