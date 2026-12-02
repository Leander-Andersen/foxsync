import { revokeDevice } from "./auth";
import { bad, HttpError, json, randomToken, readJson, sha256hex, ulid, validName } from "./util";

const ENROLL_TTL_MS = 15 * 60 * 1000;
const POLL_INTERVAL_S = 5;
const ACCESS_TTL_S = 15 * 60;
const REFRESH_TTL_MS = 180 * 24 * 3600 * 1000;
const MAX_PENDING_PER_IP = 10;
const MAX_PENDING_TOTAL = 500;

// No I, L, O, 0, 1.
const CODE_ALPHABET = "ABCDEFGHJKMNPQRSTUVWXYZ23456789";
const USER_CODE_RE = /^[A-HJKMNP-Z2-9]{4}-[A-HJKMNP-Z2-9]{4}$/;
const DEVICE_CODE_RE = /^fsd_[A-Za-z0-9_-]{43}$/;
const REFRESH_RE = /^fsr_[A-Za-z0-9_-]{43}$/;
const AGE_PUBKEY_RE = /^age1[qpzry9x8gf2tvdw0s3jn54khce6mua7l]{58}$/;

function makeUserCode(): string {
  const limit = 256 - (256 % CODE_ALPHABET.length); // rejection sampling, no modulo bias
  let out = "";
  while (out.length < 8) {
    for (const b of crypto.getRandomValues(new Uint8Array(16))) {
      if (b < limit && out.length < 8) out += CODE_ALPHABET[b % CODE_ALPHABET.length];
    }
  }
  return `${out.slice(0, 4)}-${out.slice(4)}`;
}

export function normalizeUserCode(raw: string): string {
  const s = raw.toUpperCase().replace(/[\s]/g, "");
  const code = s.length === 8 ? `${s.slice(0, 4)}-${s.slice(4)}` : s;
  if (!USER_CODE_RE.test(code)) bad("invalid_user_code");
  return code;
}

export async function enrollStart(req: Request, env: Env): Promise<Response> {
  const body = await readJson(req);
  const name = validName(body.name, 64);
  const pubkey = body.pubkey;
  if (typeof pubkey !== "string" || !AGE_PUBKEY_RE.test(pubkey)) bad("invalid_pubkey");

  const now = Date.now();
  const ipHash = await sha256hex(`ip:${req.headers.get("cf-connecting-ip") ?? "unknown"}`);
  const counts = await env.DB.batch([
    env.DB.prepare("SELECT COUNT(*) AS n FROM enrollments WHERE ip_hash = ?1 AND status = 'pending' AND expires_at > ?2").bind(
      ipHash,
      now,
    ),
    env.DB.prepare("SELECT COUNT(*) AS n FROM enrollments WHERE status = 'pending' AND expires_at > ?1").bind(now),
  ]);
  const perIp = (counts[0]?.results[0] as { n: number } | undefined)?.n ?? 0;
  const total = (counts[1]?.results[0] as { n: number } | undefined)?.n ?? 0;
  if (perIp >= MAX_PENDING_PER_IP || total >= MAX_PENDING_TOTAL) {
    throw new HttpError(429, "too_many_pending_enrollments");
  }

  const deviceCode = randomToken("fsd_");
  const deviceCodeHash = await sha256hex(deviceCode);
  let userCode = "";
  for (let attempt = 0; attempt < 5 && !userCode; attempt++) {
    const candidate = makeUserCode();
    try {
      await env.DB.prepare(
        `INSERT INTO enrollments (user_code, device_code_hash, name, pubkey, ip_hash, status, created_at, expires_at)
         VALUES (?1, ?2, ?3, ?4, ?5, 'pending', ?6, ?7)`,
      )
        .bind(candidate, deviceCodeHash, name, pubkey, ipHash, now, now + ENROLL_TTL_MS)
        .run();
      userCode = candidate;
    } catch (e) {
      if (!/UNIQUE|constraint/i.test(String(e))) throw e;
    }
  }
  if (!userCode) throw new HttpError(503, "try_again");

  const origin = new URL(req.url).origin;
  return json({
    device_code: deviceCode,
    user_code: userCode,
    verify_url: `${origin}/app/#/enroll`,
    interval: POLL_INTERVAL_S,
    expires_in: ENROLL_TTL_MS / 1000,
  });
}

async function issueTokens(env: Env, deviceId: string, now: number) {
  const refresh = randomToken("fsr_");
  const access = randomToken("fsa_");
  const [rh, ah] = await Promise.all([sha256hex(refresh), sha256hex(access)]);
  await env.DB.batch([
    env.DB.prepare("INSERT INTO refresh_tokens (token_hash, device_id, created_at, expires_at) VALUES (?1, ?2, ?3, ?4)").bind(
      rh,
      deviceId,
      now,
      now + REFRESH_TTL_MS,
    ),
    env.DB.prepare("INSERT INTO access_tokens (token_hash, device_id, expires_at) VALUES (?1, ?2, ?3)").bind(
      ah,
      deviceId,
      now + ACCESS_TTL_S * 1000,
    ),
    env.DB.prepare("DELETE FROM access_tokens WHERE device_id = ?1 AND expires_at <= ?2").bind(deviceId, now),
  ]);
  return { refresh, access };
}

export async function enrollPoll(req: Request, env: Env): Promise<Response> {
  const body = await readJson(req);
  const dc = body.device_code;
  if (typeof dc !== "string" || !DEVICE_CODE_RE.test(dc)) bad("invalid_device_code");
  const now = Date.now();
  const hash = await sha256hex(dc);
  const row = await env.DB.prepare(
    "SELECT status, device_id, expires_at FROM enrollments WHERE device_code_hash = ?1",
  )
    .bind(hash)
    .first<{ status: string; device_id: string | null; expires_at: number }>();
  if (!row) throw new HttpError(404, "unknown_device_code");

  if (row.status === "denied") throw new HttpError(403, "denied");
  if (row.status === "consumed") throw new HttpError(410, "already_consumed");
  if (row.status === "pending") {
    if (row.expires_at <= now) throw new HttpError(410, "expired");
    throw new HttpError(428, "authorization_pending", { interval: POLL_INTERVAL_S });
  }
  // approved: atomically claim the one-time delivery of the refresh token
  const claim = await env.DB.prepare(
    "UPDATE enrollments SET status = 'consumed' WHERE device_code_hash = ?1 AND status = 'approved'",
  )
    .bind(hash)
    .run();
  if ((claim.meta.changes ?? 0) !== 1) throw new HttpError(410, "already_consumed");
  const { refresh } = await issueTokens(env, row.device_id!, now);
  return json({ device_id: row.device_id, refresh_token: refresh }, 200, { "cache-control": "no-store" });
}

export async function tokenExchange(req: Request, env: Env): Promise<Response> {
  const body = await readJson(req);
  const rt = body.refresh_token;
  if (typeof rt !== "string" || !REFRESH_RE.test(rt)) throw new HttpError(401, "invalid_refresh_token");
  const now = Date.now();
  const hash = await sha256hex(rt);
  const row = await env.DB.prepare(
    `SELECT r.device_id AS device_id, r.expires_at AS expires_at, r.used_at AS used_at, d.revoked_at AS revoked_at
       FROM refresh_tokens r JOIN devices d ON d.id = r.device_id WHERE r.token_hash = ?1`,
  )
    .bind(hash)
    .first<{ device_id: string; expires_at: number; used_at: number | null; revoked_at: number | null }>();
  if (!row || row.revoked_at !== null) throw new HttpError(401, "invalid_refresh_token");
  const acct = await env.DB.prepare(
    "SELECT a.disabled_at AS disabled_at FROM devices d LEFT JOIN accounts a ON a.id = d.account_id WHERE d.id = ?1",
  )
    .bind(row.device_id)
    .first<{ disabled_at: number | null }>();
  if (acct?.disabled_at) throw new HttpError(403, "account_disabled");
  if (row.used_at !== null) {
    await revokeDevice(env, row.device_id); // reuse of a rotated token
    throw new HttpError(401, "token_reuse_detected");
  }
  if (row.expires_at <= now) throw new HttpError(401, "invalid_refresh_token");

  // Atomic rotation: only one concurrent caller can flip used_at.
  const flip = await env.DB.prepare("UPDATE refresh_tokens SET used_at = ?1 WHERE token_hash = ?2 AND used_at IS NULL")
    .bind(now, hash)
    .run();
  if ((flip.meta.changes ?? 0) !== 1) {
    await revokeDevice(env, row.device_id);
    throw new HttpError(401, "token_reuse_detected");
  }
  const { refresh, access } = await issueTokens(env, row.device_id, now);
  await env.DB.prepare("UPDATE devices SET last_seen_at = ?1 WHERE id = ?2").bind(now, row.device_id).run();
  return json({ access_token: access, expires_in: ACCESS_TTL_S, refresh_token: refresh }, 200, {
    "cache-control": "no-store",
  });
}

// ---- approval side (browser, behind Access) ----

/** Admin: every pending enrollment (codes are otherwise typed, never listed). */
export async function adminListEnrollments(env: Env): Promise<Response> {
  const { results } = await env.DB.prepare(
    `SELECT user_code, name, pubkey, created_at, expires_at FROM enrollments
      WHERE status = 'pending' AND expires_at > ?1 ORDER BY created_at DESC LIMIT 100`,
  )
    .bind(Date.now())
    .all();
  return json({ enrollments: results });
}

/**
 * Approve or deny the pending enrollment with the typed code. Approving binds the new device to the
 * approver's own account (atomically: the device row and the status flip are one transaction).
 */
export async function userDecide(env: Env, accountId: string, actor: string, rawCode: string, approve: boolean): Promise<Response> {
  const userCode = normalizeUserCode(rawCode);
  const now = Date.now();
  if (!approve) {
    const [r] = await env.DB.batch([
      env.DB.prepare("UPDATE enrollments SET status = 'denied' WHERE user_code = ?1 AND status = 'pending' AND expires_at > ?2").bind(
        userCode,
        now,
      ),
      env.DB.prepare(
        "INSERT INTO audit_log (id, at, actor_email, action, target, detail) SELECT ?1, ?2, ?3, 'enrollment.deny', ?4, ?5 WHERE changes() = 1",
      ).bind(ulid(now), now, actor, userCode, JSON.stringify({ account_id: accountId })),
    ]);
    if ((r?.meta.changes ?? 0) !== 1) throw new HttpError(404, "no_pending_enrollment");
    return json({ ok: true });
  }
  const deviceId = ulid(now);
  const [ins] = await env.DB.batch([
    env.DB.prepare(
      `INSERT INTO devices (id, name, pubkey, created_at, account_id)
       SELECT ?1, e.name, e.pubkey, ?3, ?4 FROM enrollments e
        WHERE e.user_code = ?2 AND e.status = 'pending' AND e.expires_at > ?3
          AND EXISTS (SELECT 1 FROM accounts WHERE id = ?4 AND disabled_at IS NULL)`,
    ).bind(deviceId, userCode, now, accountId),
    env.DB.prepare(
      `UPDATE enrollments SET status = 'approved', device_id = ?1, account_id = ?4
        WHERE user_code = ?2 AND status = 'pending' AND expires_at > ?3 AND changes() = 1`,
    ).bind(deviceId, userCode, now, accountId),
    env.DB.prepare(
      "INSERT INTO audit_log (id, at, actor_email, action, target, detail) SELECT ?1, ?2, ?3, 'enrollment.approve', ?4, ?5 WHERE changes() = 1",
    ).bind(ulid(now), now, actor, deviceId, JSON.stringify({ account_id: accountId })),
  ]);
  if ((ins?.meta.changes ?? 0) !== 1) throw new HttpError(404, "no_pending_enrollment");
  return json({ device_id: deviceId });
}
