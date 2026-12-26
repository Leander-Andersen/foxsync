import { revokeDevice } from "./auth";
import { GEN_IS, approvalWarning, hwSalt, isBlocked, readGen, storeStmts, storedReport, type Hit, type Report } from "./hardware";
import { bad, HttpError, json, randomToken, readJson, sha256hex, ulid, validName } from "./util";

const ENROLL_TTL_MS = 10 * 60 * 1000;
/** A rotated refresh token is accepted again this long, while its successor was never used: the answer may not have arrived. */
export const REFRESH_RETRY_MS = 24 * 3600 * 1000;
/** refresh_tokens.grace_used of a successor that a retry replaced before anyone used it (child_hash = the replacement). */
const REPLACED = 2;
/** A consumed enrollment hands out its token again this long, while that token is unused: the answer may not have arrived. */
export const ENROLL_REDELIVER_MS = 60 * 1000;
const POLL_INTERVAL_S = 5;
const ACCESS_TTL_S = 15 * 60;
const REFRESH_TTL_MS = 180 * 24 * 3600 * 1000;
const MAX_PENDING_PER_IP = 10; // per IPv4 address / IPv6 /64
const MAX_PENDING_PER_NET = 30; // per IPv4 /24 / IPv6 /48
const MAX_PENDING_TOTAL = 2000; // backstop only: one actor is stopped by the per-address and per-network caps long before
const MAX_BAD_CODES = 10; // wrong approval codes per Access identity per BAD_CODE_WINDOW_MS
const BAD_CODE_WINDOW_MS = 10 * 60 * 1000;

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

/**
 * The client-network buckets the pending-enrollment caps count by: fine = the IPv4 address or the IPv6 /64
 * (a single subscriber owns a whole /64, so per-address counting would be meaningless), coarse = IPv4 /24 or IPv6 /48.
 */
export function ipBuckets(ip: string): { fine: string; coarse: string } {
  const v = ip.trim().toLowerCase();
  const mapped = /^::ffff:(\d{1,3}(?:\.\d{1,3}){3})$/.exec(v);
  const v4 = mapped ? mapped[1]! : v;
  if (/^\d{1,3}(\.\d{1,3}){3}$/.test(v4)) return { fine: v4, coarse: v4.split(".").slice(0, 3).join(".") + ".0/24" };
  if (v.includes(":") && /^[0-9a-f:]+$/.test(v)) {
    const g = expandV6(v);
    if (g) return { fine: g.slice(0, 4).join(":") + "::/64", coarse: g.slice(0, 3).join(":") + "::/48" };
  }
  return { fine: "unknown", coarse: "unknown" };
}

function expandV6(v: string): string[] | null {
  const halves = v.split("::");
  if (halves.length > 2) return null;
  const head = halves[0] ? halves[0].split(":") : [];
  const tail = halves.length === 2 && halves[1] ? halves[1].split(":") : [];
  let groups: string[];
  if (halves.length === 2) {
    const fill = 8 - head.length - tail.length;
    if (fill < 1) return null;
    groups = [...head, ...Array<string>(fill).fill("0"), ...tail];
  } else groups = head;
  if (groups.length !== 8 || groups.some((x) => !/^[0-9a-f]{1,4}$/.test(x))) return null;
  return groups.map((x) => x.replace(/^0+(?=.)/, ""));
}

let saltMemo: string | null = null;
/** Tests only. */
export function resetIpSalt(): void {
  saltMemo = null;
}
/**
 * Server-side salt for the enrollment IP hash: the IP_HASH_SALT secret when set, else a random value generated
 * once and kept in D1 (server_secrets). Without a salt the hash of an IPv4 address is reversible in seconds.
 */
async function ipSalt(env: Env): Promise<string> {
  if (typeof env.IP_HASH_SALT === "string" && env.IP_HASH_SALT.length >= 8) return env.IP_HASH_SALT;
  if (saltMemo) return saltMemo;
  const fresh = Array.from(crypto.getRandomValues(new Uint8Array(32)), (b) => b.toString(16).padStart(2, "0")).join("");
  await env.DB.prepare("INSERT OR IGNORE INTO server_secrets (name, value) VALUES ('ip_hash_salt', ?1)").bind(fresh).run();
  const row = await env.DB.prepare("SELECT value FROM server_secrets WHERE name = 'ip_hash_salt'").first<{ value: string }>();
  if (!row) throw new HttpError(503, "try_again");
  saltMemo = row.value;
  return saltMemo;
}

export async function enrollStart(req: Request, env: Env): Promise<Response> {
  const body = await readJson(req);
  const name = validName(body.name, 64);
  const pubkey = body.pubkey;
  if (typeof pubkey !== "string" || !AGE_PUBKEY_RE.test(pubkey)) bad("invalid_pubkey");

  const now = Date.now();
  const salt = await ipSalt(env);
  const buckets = ipBuckets(req.headers.get("cf-connecting-ip") ?? "unknown");
  const [ipHash, ipGroup] = await Promise.all([sha256hex(`ip:${salt}:${buckets.fine}`), sha256hex(`net:${salt}:${buckets.coarse}`)]);
  const counts = await env.DB.batch([
    env.DB.prepare("SELECT COUNT(*) AS n FROM enrollments WHERE ip_hash = ?1 AND status = 'pending' AND expires_at > ?2").bind(
      ipHash,
      now,
    ),
    env.DB.prepare("SELECT COUNT(*) AS n FROM enrollments WHERE ip_group = ?1 AND status = 'pending' AND expires_at > ?2").bind(
      ipGroup,
      now,
    ),
    env.DB.prepare("SELECT COUNT(*) AS n FROM enrollments WHERE status = 'pending' AND expires_at > ?1").bind(now),
  ]);
  const perIp = (counts[0]?.results[0] as { n: number } | undefined)?.n ?? 0;
  const perNet = (counts[1]?.results[0] as { n: number } | undefined)?.n ?? 0;
  const total = (counts[2]?.results[0] as { n: number } | undefined)?.n ?? 0;
  if (perIp >= MAX_PENDING_PER_IP || perNet >= MAX_PENDING_PER_NET || total >= MAX_PENDING_TOTAL) {
    throw new HttpError(429, "too_many_pending_enrollments");
  }

  // two-letter country Cloudflare saw the request come from; shown to the approver (preview). Absent in local dev.
  const cc = (req as Request & { cf?: { country?: unknown } }).cf?.country;
  const country = typeof cc === "string" && /^[A-Za-z]{2}$/.test(cc) ? cc.toUpperCase() : null;
  const deviceCode = randomToken("fsd_");
  const deviceCodeHash = await sha256hex(deviceCode);
  let userCode = "";
  for (let attempt = 0; attempt < 5 && !userCode; attempt++) {
    const candidate = makeUserCode();
    try {
      await env.DB.prepare(
        `INSERT INTO enrollments (user_code, device_code_hash, name, pubkey, ip_hash, ip_group, status, created_at, expires_at, country)
         VALUES (?1, ?2, ?3, ?4, ?5, ?8, 'pending', ?6, ?7, ?9)`,
      )
        .bind(candidate, deviceCodeHash, name, pubkey, ipHash, now, now + ENROLL_TTL_MS, ipGroup, country)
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
    // what the computer hashes its hardware values with (null: this server cannot block computers)
    hw_salt: await hwSalt(env),
  });
}

export async function enrollPoll(req: Request, env: Env): Promise<Response> {
  const body = await readJson(req);
  const dc = body.device_code;
  if (typeof dc !== "string" || !DEVICE_CODE_RE.test(dc)) bad("invalid_device_code");
  const now = Date.now();
  const hash = await sha256hex(dc);
  const row = await env.DB.prepare(
    "SELECT status, device_id, expires_at, deny_reason FROM enrollments WHERE device_code_hash = ?1",
  )
    .bind(hash)
    .first<{ status: string; device_id: string | null; expires_at: number; deny_reason: string | null }>();
  if (!row) throw new HttpError(404, "unknown_device_code");

  if (row.status === "denied") throw new HttpError(403, "denied", row.deny_reason === "blocked" ? { reason: "blocked" } : undefined);
  if (row.status === "pending") {
    if (row.expires_at <= now) throw new HttpError(410, "expired");
    throw new HttpError(428, "authorization_pending", { interval: POLL_INTERVAL_S });
  }
  const refresh = randomToken("fsr_");
  const rh = await sha256hex(refresh);
  const deliver = () => json({ device_id: row.device_id, refresh_token: refresh }, 200, { "cache-control": "no-store" });
  if (row.status === "approved") {
    // atomically claim the delivery: the token is stored and the enrollment consumed in one batch
    const [ins] = await env.DB.batch([
      env.DB.prepare(
        `INSERT INTO refresh_tokens (token_hash, device_id, created_at, expires_at)
         SELECT ?1, device_id, ?2, ?3 FROM enrollments WHERE device_code_hash = ?4 AND status = 'approved'`,
      ).bind(rh, now, now + REFRESH_TTL_MS, hash),
      env.DB.prepare("UPDATE enrollments SET status = 'consumed' WHERE device_code_hash = ?1 AND status = 'approved'").bind(hash),
    ]);
    if ((ins?.meta.changes ?? 0) === 1) return deliver();
  }
  // Delivered before. Whoever holds the device code (the same proof as the first time) gets a new token for a minute,
  // while the device never used the one it got; that one is replaced, so there is still only one.
  const unused = await env.DB.prepare(
    `SELECT t.token_hash AS token_hash FROM refresh_tokens t WHERE t.device_id = ?1 AND t.used_at IS NULL AND t.created_at > ?2
        AND NOT EXISTS (SELECT 1 FROM refresh_tokens u WHERE u.device_id = ?1 AND u.used_at IS NOT NULL AND u.grace_used != ${REPLACED})`,
  )
    .bind(row.device_id, now - ENROLL_REDELIVER_MS)
    .first<{ token_hash: string }>();
  if (unused) {
    const [ins] = await env.DB.batch([
      // created_at is kept: asking again does not extend the minute
      env.DB.prepare(
        `INSERT INTO refresh_tokens (token_hash, device_id, created_at, expires_at)
         SELECT ?1, device_id, created_at, expires_at FROM refresh_tokens WHERE token_hash = ?2 AND used_at IS NULL`,
      ).bind(rh, unused.token_hash),
      ...replaceStmts(env, rh, unused.token_hash, now),
    ]);
    if ((ins?.meta.changes ?? 0) === 1) return deliver();
  }
  throw new HttpError(410, "already_consumed");
}

/** `lost` was never used and `rh` (inserted earlier in the same batch) takes its place: kept, but no longer live. */
function replaceStmts(env: Env, rh: string, lost: string, now: number): D1PreparedStatement[] {
  const issued = "EXISTS (SELECT 1 FROM refresh_tokens WHERE token_hash = ?1)";
  return [
    // earlier replaced ones follow the newest
    env.DB.prepare(`UPDATE refresh_tokens SET child_hash = ?1 WHERE child_hash = ?2 AND grace_used = ${REPLACED} AND ${issued}`).bind(rh, lost),
    env.DB.prepare(`UPDATE refresh_tokens SET used_at = ?3, grace_used = ${REPLACED}, child_hash = ?1 WHERE token_hash = ?2 AND ${issued}`).bind(
      rh,
      lost,
      now,
    ),
  ];
}

interface RefreshRow {
  device_id: string;
  expires_at: number;
  used_at: number | null;
  child_hash: string | null;
  grace_used: number;
  revoked_at: number | null;
  /** the row child_hash names: whether it exists, and when it was used */
  child: string | null;
  child_used_at: number | null;
}

/**
 * Issue the successor of the token `parent` in ONE D1 batch (a transaction): there is never a used token without a
 * stored successor. `lost` is the successor of an earlier answer that was never used; it is replaced, so one token at a
 * time is live. null = the state changed since it was read (a concurrent request): nothing was written.
 */
async function issueTokens(env: Env, deviceId: string, now: number, parent: string, lost: string | null) {
  const refresh = randomToken("fsr_");
  const access = randomToken("fsa_");
  const [rh, ah] = await Promise.all([sha256hex(refresh), sha256hex(access)]);
  const issued = "EXISTS (SELECT 1 FROM refresh_tokens WHERE token_hash = ?1)";
  const insert = env.DB.prepare(
    `INSERT INTO refresh_tokens (token_hash, device_id, created_at, expires_at)
     SELECT ?1, p.device_id, ?2, ?3 FROM refresh_tokens p WHERE p.token_hash = ?4 AND ` +
      (lost === null
        ? "p.used_at IS NULL AND ?5 IS NULL"
        : "p.child_hash = ?5 AND EXISTS (SELECT 1 FROM refresh_tokens c WHERE c.token_hash = ?5 AND c.used_at IS NULL)"),
  ).bind(rh, now, now + REFRESH_TTL_MS, parent, lost);
  const link =
    lost === null
      ? [env.DB.prepare(`UPDATE refresh_tokens SET used_at = ?3, child_hash = ?1 WHERE token_hash = ?2 AND ${issued}`).bind(rh, parent, now)]
      : [
          env.DB.prepare(`UPDATE refresh_tokens SET child_hash = ?1 WHERE token_hash = ?2 AND ${issued}`).bind(rh, parent),
          ...replaceStmts(env, rh, lost, now),
        ];
  const [ins] = await env.DB.batch([
    insert,
    ...link,
    env.DB.prepare(`INSERT INTO access_tokens (token_hash, device_id, expires_at) SELECT ?2, ?3, ?4 WHERE ${issued}`).bind(
      rh,
      ah,
      deviceId,
      now + ACCESS_TTL_S * 1000,
    ),
    env.DB.prepare("DELETE FROM access_tokens WHERE device_id = ?1 AND expires_at <= ?2").bind(deviceId, now),
    env.DB.prepare(`UPDATE devices SET last_seen_at = ?3 WHERE id = ?2 AND ${issued}`).bind(rh, deviceId, now),
  ]);
  return (ins?.meta.changes ?? 0) === 1 ? { refresh, access } : null;
}

export async function tokenExchange(req: Request, env: Env): Promise<Response> {
  const body = await readJson(req);
  const rt = body.refresh_token;
  if (typeof rt !== "string" || !REFRESH_RE.test(rt)) throw new HttpError(401, "invalid_refresh_token");
  const now = Date.now();
  const hash = await sha256hex(rt);
  // more than one round only when another request changed the chain between the read and the write
  for (let attempt = 0; attempt < 5; attempt++) {
    const row = await env.DB.prepare(
      `SELECT r.device_id AS device_id, r.expires_at AS expires_at, r.used_at AS used_at, r.child_hash AS child_hash,
              r.grace_used AS grace_used, d.revoked_at AS revoked_at, c.token_hash AS child, c.used_at AS child_used_at
         FROM refresh_tokens r JOIN devices d ON d.id = r.device_id
         LEFT JOIN refresh_tokens c ON c.token_hash = r.child_hash WHERE r.token_hash = ?1`,
    )
      .bind(hash)
      .first<RefreshRow>();
    if (!row || row.revoked_at !== null) throw new HttpError(401, "invalid_refresh_token");
    const acct = await env.DB.prepare(
      "SELECT a.disabled_at AS disabled_at FROM devices d LEFT JOIN accounts a ON a.id = d.account_id WHERE d.id = ?1",
    )
      .bind(row.device_id)
      .first<{ disabled_at: number | null }>();
    if (acct?.disabled_at) throw new HttpError(403, "account_disabled");
    if (row.expires_at <= now) throw new HttpError(401, "invalid_refresh_token");
    const successorUnused = row.child !== null && row.child_used_at === null;
    // A replaced successor is only a stale token. Once its replacement moved on, two parties hold this chain: reuse.
    if (row.grace_used === REPLACED && successorUnused) throw new HttpError(401, "invalid_refresh_token");
    // Used: an answer that never arrived looks exactly like reuse. Nobody used what it carried, so hand out another.
    const retry = row.used_at !== null && row.grace_used !== REPLACED && successorUnused && now - row.used_at <= REFRESH_RETRY_MS;
    if (row.used_at !== null && !retry) {
      await revokeDevice(env, row.device_id); // reuse of a rotated token
      throw new HttpError(401, "token_reuse_detected");
    }
    const t = await issueTokens(env, row.device_id, now, hash, retry ? row.child_hash : null);
    if (t) {
      return json({ access_token: t.access, expires_in: ACCESS_TTL_S, refresh_token: t.refresh }, 200, { "cache-control": "no-store" });
    }
  }
  throw new HttpError(503, "try_again");
}

// ---- approval side (browser, behind Access) ----

/** Admin: every pending enrollment (codes are otherwise typed, never listed). */
export async function adminListEnrollments(env: Env): Promise<Response> {
  const { results } = await env.DB.prepare(
    `SELECT user_code, name, pubkey, created_at, expires_at, country FROM enrollments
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
  return withCodeLimit(env, accountId, actor, approve, () => decide(env, accountId, actor, rawCode, approve));
}

/**
 * Preview the pending enrollment with this code before approving it: device name, when it asked, the country the
 * request came from and the device key fingerprint (what the new computer prints). Same account auth and the same
 * wrong-code rate limit as approve/deny, so the preview cannot be used to guess codes either.
 */
export async function userPreview(env: Env, accountId: string, actor: string, rawCode: string): Promise<Response> {
  return withCodeLimit(env, accountId, actor, false, async () => {
    const userCode = normalizeUserCode(rawCode);
    const row = await env.DB.prepare(
      "SELECT name, pubkey, created_at, expires_at, country, hardware FROM enrollments WHERE user_code = ?1 AND status = 'pending' AND expires_at > ?2",
    )
      .bind(userCode, Date.now())
      .first<{ name: string; pubkey: string; created_at: number; expires_at: number; country: string | null; hardware: string | null }>();
    if (!row) throw new HttpError(404, "no_pending_enrollment");
    // a blocked computer is turned away at once, so that it can say why without anybody pressing a button
    const hardware = storedReport(row.hardware);
    const hit = await isBlocked(env, hardware);
    if (hit) await refuseBlocked(env, accountId, actor, userCode, row.name, hit, hardware!);
    return json({
      user_code: userCode,
      name: row.name,
      created_at: row.created_at,
      expires_at: row.expires_at,
      country: row.country,
      fingerprint: await fingerprint(row.pubkey),
      blocked: !!hit,
      warning: hit ? null : await approvalWarning(env, hardware),
    });
  });
}

/** Turns the enrollment down and keeps what an administrator needs to see why, and to let the computer in after all. */
async function refuseBlocked(
  env: Env,
  accountId: string,
  actor: string,
  userCode: string,
  name: string,
  hit: Hit,
  hardware: Report & { key_id: string },
): Promise<void> {
  const now = Date.now();
  const id = ulid(now);
  await env.DB.batch([
    env.DB.prepare(
      "UPDATE enrollments SET status = 'denied', deny_reason = 'blocked', hardware = NULL WHERE user_code = ?1 AND status = 'pending' AND expires_at > ?2",
    ).bind(userCode, now),
    env.DB.prepare(
      "INSERT INTO audit_log (id, at, actor_email, action, target, detail) SELECT ?1, ?2, ?3, 'enrollment.blocked', ?4, ?5 WHERE changes() = 1",
    ).bind(ulid(now), now, actor, userCode, JSON.stringify({ account_id: accountId, name, block: hit.block.device_id, matched: hit.m.kinds, refusal: id })),
    env.DB.prepare(
      `INSERT INTO hardware_refusals (id, at, user_code, account_id, name, block_device_id, kinds, shared, of_parts, parts, key_id)
       SELECT ?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11 WHERE changes() = 1`,
    ).bind(id, now, userCode, accountId, name, hit.block.device_id, JSON.stringify(hit.m.kinds), hit.m.shared, hit.m.of, JSON.stringify(hardware.values), hardware.key_id),
  ]);
}

const B32 = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567";

/** Device key fingerprint, identical to crypt.Fingerprint (agent) and fingerprint() (ui): first 80 bits of SHA-256 of the recipient, base32, XXXX-XXXX-XXXX-XXXX. */
export async function fingerprint(recipient: string): Promise<string> {
  const d = new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(recipient))).subarray(0, 10);
  let bits = 0;
  let acc = 0;
  let s = "";
  for (const byte of d) {
    acc = (acc << 8) | byte;
    bits += 8;
    while (bits >= 5) {
      s += B32[(acc >>> (bits - 5)) & 31];
      bits -= 5;
      acc &= (1 << bits) - 1;
    }
  }
  return `${s.slice(0, 4)}-${s.slice(4, 8)}-${s.slice(8, 12)}-${s.slice(12, 16)}`;
}

async function withCodeLimit(env: Env, accountId: string, actor: string, approve: boolean, fn: () => Promise<Response>): Promise<Response> {
  // Wrong codes are rate limited per Access identity and audited, so guessing is slow and visible.
  const since = Date.now() - BAD_CODE_WINDOW_MS;
  const fails = await env.DB.prepare("SELECT COUNT(*) AS n FROM audit_log WHERE actor_email = ?1 AND action = 'enrollment.bad_code' AND at > ?2")
    .bind(actor, since)
    .first<{ n: number }>();
  if ((fails?.n ?? 0) >= MAX_BAD_CODES) throw new HttpError(429, "too_many_wrong_codes");
  try {
    return await fn();
  } catch (e) {
    if (e instanceof HttpError && (e.code === "no_pending_enrollment" || e.code === "invalid_user_code")) {
      const now = Date.now();
      await env.DB.prepare("INSERT INTO audit_log (id, at, actor_email, action, target, detail) VALUES (?1, ?2, ?3, 'enrollment.bad_code', NULL, ?4)")
        .bind(ulid(now), now, actor, JSON.stringify({ account_id: accountId, approve }))
        .run();
    }
    throw e;
  }
}

async function decide(env: Env, accountId: string, actor: string, rawCode: string, approve: boolean): Promise<Response> {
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
  for (let attempt = 0; attempt < 3; attempt++) {
    const gen = await readGen(env);
    const now = Date.now();
    const waiting = await env.DB.prepare("SELECT name, hardware FROM enrollments WHERE user_code = ?1 AND status = 'pending' AND expires_at > ?2")
      .bind(userCode, now)
      .first<{ name: string; hardware: string | null }>();
    const hardware = storedReport(waiting?.hardware ?? null);
    const hit = waiting ? await isBlocked(env, hardware) : null;
    if (hit) {
      await refuseBlocked(env, accountId, actor, userCode, waiting!.name, hit, hardware!);
      throw new HttpError(409, "device_blocked");
    }
    const deviceId = ulid(now);
    const [ins] = await env.DB.batch([
      env.DB.prepare(
        `INSERT INTO devices (id, name, pubkey, created_at, account_id)
         SELECT ?1, e.name, e.pubkey, ?3, ?4 FROM enrollments e
          WHERE e.user_code = ?2 AND e.status = 'pending' AND e.expires_at > ?3
            AND EXISTS (SELECT 1 FROM accounts WHERE id = ?4 AND disabled_at IS NULL)
            AND ${GEN_IS("?5")}`,
      ).bind(deviceId, userCode, now, accountId, gen),
      env.DB.prepare(
        `UPDATE enrollments SET status = 'approved', device_id = ?1, account_id = ?4
          WHERE user_code = ?2 AND status = 'pending' AND expires_at > ?3 AND changes() = 1`,
      ).bind(deviceId, userCode, now, accountId),
      env.DB.prepare(
        "INSERT INTO audit_log (id, at, actor_email, action, target, detail) SELECT ?1, ?2, ?3, 'enrollment.approve', ?4, ?5 WHERE changes() = 1",
      ).bind(ulid(now), now, actor, deviceId, JSON.stringify({ account_id: accountId })),
      // the parts move to the computer they belong to, in the same transaction that makes it
      ...(hardware ? storeStmts(env, deviceId, hardware, now) : []),
      env.DB.prepare("UPDATE enrollments SET hardware = NULL WHERE device_id = ?1").bind(deviceId),
    ]);
    if ((ins?.meta.changes ?? 0) === 1) return json({ device_id: deviceId });
    // nothing was written: either the code is gone, or a block was made since it was looked at, and it is looked at again
    if ((await readGen(env)) === gen) throw new HttpError(404, "no_pending_enrollment");
  }
  throw new HttpError(503, "try_again");
}
