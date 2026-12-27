import { asAdmin } from "./admins";
import type { UserCtx } from "./auth";
import type { DeviceCtx } from "./auth";
import { fingerprint } from "./enroll";
import { hardwareMissing, hwSalt } from "./hardware";
import { moveStartOver } from "./startover";
import { HEX64_RE, ULID_RE, HttpError, auditStmt, bad, ctEqual, guard, guardedBatch, json, parseUlid, readJson, step, ulid } from "./util";

/** SQL: no computer of account `acc` that is still connected has a wrapped copy of key `kid`. */
const noCopy = (kid: string, acc: string) =>
  `NOT EXISTS (SELECT 1 FROM device_keys c JOIN devices x ON x.id = c.device_id WHERE c.key_id = ${kid} AND x.account_id = ${acc} AND x.revoked_at IS NULL)`;
/** SQL: the computer of vote `v` has a wrapped copy of the key it voted on. */
const VOTER_HAS_COPY = "EXISTS (SELECT 1 FROM device_keys c WHERE c.device_id = v.device_id AND c.key_id = v.key_id)";
/** A vote goes away, what it showed about its computer stays (DESIGN section 93). */
const keepSigns = (env: Env, kid: string) => env.DB.prepare("INSERT OR IGNORE INTO key_signs (key_id, device_id) SELECT key_id, device_id FROM key_verifier_votes WHERE key_id = ?1").bind(kid);

/** age ciphertext, binary-as-base64 or armored: printable ASCII + newlines only. */
export function validWrapped(w: unknown): string {
  if (typeof w !== "string" || w.length < 1 || w.length > 8192 || !/^[\x20-\x7e\r\n]+$/.test(w)) bad("invalid_wrapped");
  return w;
}

/** GET /api/me: device, account and the wrapped keys this device holds. */
/** How many key ids one request may name; the computer sends the newest and says when there are more. */
export const MAX_HELD = 100;

export async function me(env: Env, dev: DeviceCtx, ctx?: ExecutionContext, held?: string | null, more = false): Promise<Response> {
  // The computer says which keys it holds (none: an empty list; `more`: not all fit). A claim that only ever makes
  // "start over" refuse; that it said anything at all is what lets the server count it as answered (DESIGN section 93).
  if (held !== null && held !== undefined) {
    const all = held.split(",").filter((x) => ULID_RE.test(x));
    const ids = all.slice(0, MAX_HELD);
    const now = Date.now();
    await env.DB.batch([
      env.DB.prepare("INSERT OR IGNORE INTO key_signs (key_id, device_id) SELECT key_id, ?2 FROM account_keys WHERE account_id = ?1 AND key_id IN (SELECT value FROM json_each(?3))").bind(dev.accountId, dev.id, JSON.stringify(ids)),
      env.DB.prepare("UPDATE devices SET keys_reported_at = ?1, keys_reported_more = ?2 WHERE id = ?3 AND (keys_reported_at IS NULL OR keys_reported_at < ?4 OR keys_reported_more != ?2)").bind(
        now,
        more || all.length > MAX_HELD ? 1 : 0,
        dev.id,
        now - 3600_000,
      ),
    ]);
  }
  const [d, a, keys, all, ends, reset] = await env.DB.batch([
    env.DB.prepare("SELECT id, name, pubkey, created_at FROM devices WHERE id = ?1").bind(dev.id),
    env.DB.prepare("SELECT id, name, primary_key_id FROM accounts WHERE id = ?1").bind(dev.accountId),
    env.DB.prepare("SELECT key_id, wrapped FROM device_keys WHERE device_id = ?1 ORDER BY key_id").bind(dev.id),
    env.DB.prepare(
      `SELECT key_id, verifier_hash IS NULL AS no_verifier,
              EXISTS (SELECT 1 FROM key_verifier_votes v WHERE v.key_id = account_keys.key_id AND v.device_id = ?2) AS voted
         FROM account_keys WHERE account_id = ?1 ORDER BY key_id`,
    ).bind(dev.accountId, dev.id),
    env.DB.prepare("SELECT key_id, endorsed_by, endorsement FROM key_endorsements WHERE account_id = ?1 ORDER BY key_id, endorsed_by LIMIT 500").bind(dev.accountId),
    env.DB.prepare("SELECT 1 AS x FROM key_resets WHERE account_id = ?1").bind(dev.accountId),
  ]);
  const device = d?.results[0] as { id: string; name: string; pubkey: string; created_at: number } | undefined;
  const acc = a?.results[0] as { id: string; name: string; primary_key_id: string | null } | undefined;
  if (!device || !acc) throw new HttpError(401, "unauthorized");
  // a computer that waits for the new key moves the start over on, after its answer
  // for blocking computers (DESIGN section 99); a failure here must not take the keys away from a computer
  const [hwSaltValue, hwMissing] = await Promise.all([hwSalt(env), step("hardware state", () => hardwareMissing(env, dev.id), false)]);
  if (reset?.results.length && ctx) ctx.waitUntil(step(`start over of account ${dev.accountId}`, () => moveStartOver(env, dev.accountId), undefined));
  return json({
    device: { ...device, hw_missing: hwMissing },
    account: {
      hw_salt: hwSaltValue,
      id: acc.id,
      name: acc.name,
      primary_key_id: acc.primary_key_id,
      // while a start over runs (DESIGN section 93) a waiting computer keeps waiting instead of making a key
      has_key: acc.primary_key_id !== null || (reset?.results.length ?? 0) > 0,
      key_ids: (all?.results ?? []).map((r) => (r as { key_id: string }).key_id),
      // keys with no verifier recorded yet that this device has not proposed one for (POST /api/keys/:kid/verifier)
      unverified_key_ids: (all?.results ?? []).filter((r) => (r as { no_verifier: number }).no_verifier === 1 && (r as { voted: number }).voted === 0).map((r) => (r as { key_id: string }).key_id),
      // proofs that a key was endorsed by another key (DESIGN section 31): only a device holding the endorsing key can check one
      endorsements: ends?.results ?? [],
    },
    keys: keys?.results ?? [],
  });
}

/** An optional verifier hash (see keyVerifier): 64 lowercase hex characters, or absent. */
function optVerifierHash(v: unknown): string | null {
  if (v === undefined || v === null) return null;
  if (typeof v !== "string" || !HEX64_RE.test(v)) bad("invalid_verifier");
  return v;
}

const SELF_FAILS_PER_HOUR = 10;

/** SHA-256 of the 32 raw bytes a 64-hex verifier encodes, as lowercase hex (what account_keys.verifier_hash holds). */
async function hashVerifier(v: string): Promise<string> {
  const raw = new Uint8Array(32);
  for (let i = 0; i < 32; i++) raw[i] = parseInt(v.slice(2 * i, 2 * i + 2), 16);
  const d = new Uint8Array(await crypto.subtle.digest("SHA-256", raw));
  let out = "";
  for (const b of d) out += b.toString(16).padStart(2, "0");
  return out;
}

/** POST /api/keys {key_id, wrapped, verifier_hash?}: the account's first key, wrapped for the calling device. 409 if one exists. */
export async function createFirstKey(req: Request, env: Env, dev: DeviceCtx): Promise<Response> {
  const body = await readJson(req, 16 * 1024);
  const keyId = parseUlid(body.key_id as string, "invalid_key_id");
  const wrapped = validWrapped(body.wrapped);
  const verifierHash = optVerifierHash(body.verifier_hash);
  const now = Date.now();
  let res;
  try {
    // One transaction. The first statement only inserts when the account has no key at all, so two devices
    // racing to be "first" cannot both win.
    res = await env.DB.batch([
      env.DB.prepare(
        `INSERT INTO account_keys (key_id, account_id, created_at, created_by_device, verifier_hash)
         SELECT ?1, ?2, ?3, ?4, ?5 WHERE NOT EXISTS (SELECT 1 FROM account_keys WHERE account_id = ?2)
           AND EXISTS (SELECT 1 FROM devices WHERE id = ?4 AND account_id = ?2 AND revoked_at IS NULL)
           AND NOT EXISTS (SELECT 1 FROM key_resets WHERE account_id = ?2)`,
      ).bind(keyId, dev.accountId, now, dev.id, verifierHash),
      env.DB.prepare(
        `INSERT INTO device_keys (device_id, key_id, wrapped)
         SELECT ?4, ?1, ?5 WHERE EXISTS (SELECT 1 FROM account_keys WHERE key_id = ?1 AND account_id = ?2 AND created_by_device = ?4)`,
      ).bind(keyId, dev.accountId, now, dev.id, wrapped),
      env.DB.prepare(
        `UPDATE accounts SET primary_key_id = ?1
          WHERE id = ?2 AND primary_key_id IS NULL AND EXISTS (SELECT 1 FROM account_keys WHERE key_id = ?1 AND account_id = ?2)`,
      ).bind(keyId, dev.accountId),
    ]);
  } catch (e) {
    if (/UNIQUE|constraint/i.test(String(e))) throw new HttpError(409, "key_exists");
    throw e;
  }
  if ((res[0]?.meta.changes ?? 0) !== 1) throw new HttpError(409, "account_has_key");
  return json({ ok: true, key_id: keyId, primary_key_id: keyId }, 201);
}

/** POST /api/devices/:did/keys {key_id, wrapped}: share a key the caller holds to another device of the same account. */
export async function shareKey(req: Request, env: Env, dev: DeviceCtx, did: string): Promise<Response> {
  parseUlid(did);
  const body = await readJson(req, 16 * 1024);
  const keyId = parseUlid(body.key_id as string, "invalid_key_id");
  const wrapped = validWrapped(body.wrapped);
  const target = await env.DB.prepare("SELECT 1 AS x FROM devices WHERE id = ?1 AND account_id = ?2 AND revoked_at IS NULL")
    .bind(did, dev.accountId)
    .first();
  if (!target) throw new HttpError(404, "device_not_found");
  const holds = await env.DB.prepare(
    `SELECT 1 AS x FROM device_keys dk JOIN account_keys k ON k.key_id = dk.key_id
      WHERE dk.device_id = ?1 AND dk.key_id = ?2 AND k.account_id = ?3`,
  )
    .bind(dev.id, keyId, dev.accountId)
    .first();
  if (!holds) throw new HttpError(403, "key_not_held");
  const r = await env.DB.prepare(
    `INSERT INTO device_keys (device_id, key_id, wrapped)
     SELECT ?1, ?2, ?3 WHERE EXISTS (SELECT 1 FROM devices WHERE id = ?1 AND account_id = ?4 AND revoked_at IS NULL)
     ON CONFLICT (device_id, key_id) DO NOTHING`,
  )
    .bind(did, keyId, wrapped, dev.accountId)
    .run();
  if ((r.meta.changes ?? 0) !== 1) throw new HttpError(409, "key_already_shared", { by: dev.id });
  return json({ ok: true });
}

/**
 * POST /api/keys/:kid/verifier {verifier_hash}: a device that holds the key proposes the key's verifier hash. It exists
 * for keys made before 0.5.1, which have no verifier (WS-13).
 *
 * A proposal is only a vote. The hash becomes the key's verifier when two different devices of the account with a wrapped
 * copy propose the same value, or when the account's owner accepts one proposal in the browser (acceptKeyVerifier). Until
 * then /self answers key_verifier_missing. A device that proposes a wrong value only holds its own vote.
 *
 * A device without a wrapped copy may propose too, but only while no connected computer has one, and its vote never
 * counts towards the two: only the owner can make it the verifier. Without that, a key whose only holder was connected
 * again could never be checked. Such a proposal neither replaces nor blocks another one.
 */
const keepSign = (env: Env, kid: string, deviceId: string) => env.DB.prepare("INSERT OR IGNORE INTO key_signs (key_id, device_id) VALUES (?1, ?2)").bind(kid, deviceId).run();

export async function setKeyVerifier(req: Request, env: Env, dev: DeviceCtx, kid: string): Promise<Response> {
  parseUlid(kid, "invalid_key_id");
  const body = await readJson(req, 4 * 1024);
  const h = optVerifierHash(body.verifier_hash);
  if (h === null) bad("invalid_verifier");
  const k = await env.DB.prepare(
    `SELECT k.verifier_hash AS h, EXISTS (SELECT 1 FROM device_keys dk WHERE dk.device_id = ?1 AND dk.key_id = k.key_id) AS held,
            ${noCopy("k.key_id", "k.account_id")} AS nobody
       FROM account_keys k WHERE k.key_id = ?2 AND k.account_id = ?3`,
  )
    .bind(dev.id, kid, dev.accountId)
    .first<{ h: string | null; held: number; nobody: number }>();
  // whoever can name the value of a key has it, whether or not the proposal is taken
  if (k) await keepSign(env, kid, dev.id);
  if (!k || (!k.held && (k.h !== null || !k.nobody))) throw new HttpError(403, "key_not_held");
  if (k.h !== null) {
    if (!ctEqual(k.h, h)) throw new HttpError(409, "key_verifier_conflict");
    return json({ ok: true, unchanged: true });
  }
  await env.DB.prepare(
    `INSERT INTO key_verifier_votes (key_id, device_id, hash, created_at) VALUES (?1, ?2, ?3, ?4)
     ON CONFLICT (key_id, device_id) DO UPDATE SET hash = excluded.hash, created_at = excluded.created_at`,
  )
    .bind(kid, dev.id, h, Date.now())
    .run();
  if (!k.held) return json({ ok: true, pending: true });
  // two different, still active devices of this account agree: the value is the verifier
  const agree = await env.DB.prepare(
    `SELECT COUNT(*) AS n FROM key_verifier_votes v JOIN devices d ON d.id = v.device_id
      WHERE v.key_id = ?1 AND v.hash = ?2 AND d.account_id = ?3 AND d.revoked_at IS NULL AND ${VOTER_HAS_COPY}`,
  )
    .bind(kid, h, dev.accountId)
    .first<{ n: number }>();
  if ((agree?.n ?? 0) >= 2) {
    const voters = await env.DB.prepare(
      `SELECT v.device_id AS id FROM key_verifier_votes v JOIN devices d ON d.id = v.device_id
        WHERE v.key_id = ?1 AND v.hash = ?2 AND d.account_id = ?3 AND d.revoked_at IS NULL AND ${VOTER_HAS_COPY} ORDER BY v.device_id LIMIT 10`,
    )
      .bind(kid, h, dev.accountId)
      .all<{ id: string }>();
    const now = Date.now();
    await env.DB.batch([
      env.DB.prepare(
        "UPDATE account_keys SET verifier_hash = ?1, verifier_source = 'votes' WHERE key_id = ?2 AND account_id = ?3 AND verifier_hash IS NULL",
      ).bind(h, kid, dev.accountId),
      // audited only when the UPDATE above really set it (changes() is that statement's)
      env.DB.prepare(
        "INSERT INTO audit_log (id, at, actor_email, action, target, detail) SELECT ?1, ?2, ?3, 'key.verifier_promoted', ?4, ?5 WHERE changes() = 1",
      ).bind(ulid(now), now, "device:" + dev.id, kid, JSON.stringify({ account: dev.accountId, devices: voters.results.map((r) => r.id), hash_prefix: h.slice(0, 8) })),
      keepSigns(env, kid),
      env.DB.prepare("DELETE FROM key_verifier_votes WHERE key_id = ?1 AND (SELECT verifier_hash FROM account_keys WHERE key_id = ?1) IS NOT NULL").bind(kid),
    ]);
    const cur = await env.DB.prepare("SELECT verifier_hash AS h FROM account_keys WHERE key_id = ?1 AND account_id = ?2").bind(kid, dev.accountId).first<{ h: string | null }>();
    if (cur?.h && !ctEqual(cur.h, h)) throw new HttpError(409, "key_verifier_conflict");
    return json({ ok: true });
  }
  return json({ ok: true, pending: true });
}

/**
 * GET /app/api/keys/pending-verifiers: proposals waiting for a second device or for the owner (own account), grouped by
 * (key, value). `hash_prefix` is the first 8 hex characters of the proposed value so the owner can see whether two
 * proposals are the same; `votes` counts the devices behind it. Several groups for one key mean the devices disagree.
 * `unregistered`: none of the group's computers has a copy on the server, so only the owner's word backs the value.
 */
export async function listPendingVerifiers(env: Env, accountId: string): Promise<Response> {
  const { results } = await env.DB.prepare(
    `SELECT v.key_id AS key_id, v.hash AS hash, v.device_id AS device_id, d.name AS device_name, d.pubkey AS pubkey,
            v.created_at AS created_at, ${VOTER_HAS_COPY} AS has_copy
       FROM key_verifier_votes v JOIN devices d ON d.id = v.device_id
       JOIN account_keys k ON k.key_id = v.key_id
      WHERE k.account_id = ?1 AND d.account_id = ?1 AND d.revoked_at IS NULL AND k.verifier_hash IS NULL
        AND (${VOTER_HAS_COPY} OR ${noCopy("v.key_id", "?1")})
      ORDER BY v.key_id, v.hash, v.created_at LIMIT 500`,
  )
    .bind(accountId)
    .all<{ key_id: string; hash: string; device_id: string; device_name: string; pubkey: string; created_at: number; has_copy: number }>();
  const groups = new Map<string, { key_id: string; hash_prefix: string; votes: number; devices: { device_id: string; device_name: string; fingerprint: string }[]; created_at: number; unregistered: boolean }>();
  const perKey = new Map<string, number>();
  for (const r of results) {
    const g = r.key_id + "/" + r.hash;
    let x = groups.get(g);
    if (!x) {
      x = { key_id: r.key_id, hash_prefix: r.hash.slice(0, 8), votes: 0, devices: [], created_at: r.created_at, unregistered: true };
      groups.set(g, x);
      perKey.set(r.key_id, (perKey.get(r.key_id) ?? 0) + 1);
    }
    x.votes++;
    if (r.has_copy) x.unregistered = false;
    x.devices.push({ device_id: r.device_id, device_name: r.device_name, fingerprint: await fingerprint(r.pubkey) });
  }
  return json({ pending: [...groups.values()].map((x) => ({ ...x, disagree: (perKey.get(x.key_id) ?? 0) > 1 })) });
}

/**
 * POST /app/api/keys/:kid/verifier/accept {device_id, hash_prefix?}: the account's owner (a browser session, not a device)
 * accepts the proposal one device made, exactly as shown (`hash_prefix` must match when given). Only while the key has no
 * verifier. The check, the write, the removal of the votes and the audit row are ONE batch.
 */
export async function acceptKeyVerifier(req: Request, env: Env, actorEmail: string, accountId: string, kid: string): Promise<Response> {
  parseUlid(kid, "invalid_key_id");
  const body = await readJson(req, 4 * 1024);
  const did = parseUlid(body.device_id as string, "invalid_device_id");
  const prefix = typeof body.hash_prefix === "string" && /^[0-9a-f]{1,64}$/.test(body.hash_prefix) ? body.hash_prefix : null;
  if (body.hash_prefix !== undefined && prefix === null) bad("invalid_hash_prefix");
  const usable = `d.account_id = ?3 AND d.revoked_at IS NULL AND k.account_id = ?3 AND k.verifier_hash IS NULL AND (${VOTER_HAS_COPY} OR ${noCopy("v.key_id", "?3")})`;
  const from = "key_verifier_votes v JOIN devices d ON d.id = v.device_id JOIN account_keys k ON k.key_id = v.key_id WHERE v.key_id = ?1 AND v.device_id = ?2";
  const vote = await env.DB.prepare(`SELECT v.hash AS hash FROM ${from} AND ${usable}`).bind(kid, did, accountId).first<{ hash: string }>();
  if (!vote || (prefix !== null && !vote.hash.startsWith(prefix))) throw new HttpError(404, "no_pending_verifier");
  await guardedBatch(env, [
    guard(env, `EXISTS (SELECT 1 FROM ${from} AND v.hash = ?4 AND ${usable})`, kid, did, accountId, vote.hash),
    env.DB.prepare("UPDATE account_keys SET verifier_hash = ?1, verifier_source = 'accept' WHERE key_id = ?2 AND account_id = ?3 AND verifier_hash IS NULL").bind(vote.hash, kid, accountId),
    keepSigns(env, kid),
    env.DB.prepare("DELETE FROM key_verifier_votes WHERE key_id = ?1").bind(kid),
    auditStmt(env, actorEmail, "key.verifier_accept", kid, { account: accountId, device: did, hash_prefix: vote.hash.slice(0, 8) }),
  ]);
  return json({ ok: true });
}

/**
 * POST /app/api/admin/accounts/:id/keys/:kid/verifier/reset {force?} (global admin): clear the key's verifier and every
 * pending proposal, so the holders propose again. Without `force` this only works for a verifier that came from votes or an
 * owner's accept (verifier_source set); a verifier set when the key was created, or by a 0.10 Worker, needs `force: true`.
 */
export async function resetKeyVerifier(req: Request, env: Env, actor: UserCtx, accountId: string, kid: string): Promise<Response> {
  parseUlid(accountId);
  parseUlid(kid, "invalid_key_id");
  const body = await readJson(req, 1024).catch(() => ({}) as Record<string, unknown>);
  const force = body.force === true;
  const k = await env.DB.prepare("SELECT verifier_hash AS h, verifier_source AS src FROM account_keys WHERE key_id = ?1 AND account_id = ?2")
    .bind(kid, accountId)
    .first<{ h: string | null; src: string | null }>();
  if (!k) throw new HttpError(404, "key_not_found");
  if (k.h !== null && k.src === null && !force) throw new HttpError(409, "verifier_from_creation");
  await asAdmin(env, actor, [
    // copies computers registered by proving the value that is now called wrong
    env.DB.prepare("DELETE FROM device_keys WHERE key_id = ?1 AND proof_hash = (SELECT verifier_hash FROM account_keys WHERE key_id = ?1 AND account_id = ?2)").bind(kid, accountId),
    env.DB.prepare("UPDATE account_keys SET verifier_hash = NULL, verifier_source = NULL WHERE key_id = ?1 AND account_id = ?2").bind(kid, accountId),
    keepSigns(env, kid),
    env.DB.prepare("DELETE FROM key_verifier_votes WHERE key_id = ?1").bind(kid),
    auditStmt(env, actor.email, "key.verifier_reset", kid, { account: accountId, forced: force && k.src === null && k.h !== null }),
  ]);
  return json({ ok: true });
}

/**
 * POST /api/keys/:kid/self {wrapped, verifier}: a device that holds a key but has no copy on the server (it was
 * installed from a recovery key) registers its own wrapped copy. Proof of possession: SHA-256(verifier) must equal
 * the key's stored verifier_hash, so a stolen device token alone cannot claim a key. The server never sees the key.
 * Failed proofs are audited and limited to SELF_FAILS_PER_HOUR per device.
 */
export async function selfRegisterKey(req: Request, env: Env, dev: DeviceCtx, kid: string): Promise<Response> {
  parseUlid(kid, "invalid_key_id");
  const body = await readJson(req, 16 * 1024);
  const wrapped = validWrapped(body.wrapped);
  if (typeof body.verifier !== "string" || !HEX64_RE.test(body.verifier)) bad("invalid_verifier");
  const key = await env.DB.prepare("SELECT verifier_hash AS h FROM account_keys WHERE key_id = ?1 AND account_id = ?2")
    .bind(kid, dev.accountId)
    .first<{ h: string | null }>();
  if (!key) throw new HttpError(404, "key_not_found");
  const have = await env.DB.prepare("SELECT 1 AS x FROM device_keys WHERE device_id = ?1 AND key_id = ?2").bind(dev.id, kid).first();
  if (have) throw new HttpError(409, "key_already_held");
  if (key.h === null) {
    await keepSign(env, kid, dev.id);
    throw new HttpError(409, "key_verifier_missing");
  }

  const actor = "device:" + dev.id;
  const now = Date.now();
  const recent = await env.DB.prepare("SELECT COUNT(*) AS n FROM audit_log WHERE id >= ?1 AND actor_email = ?2 AND action = 'key.self_denied'")
    .bind(ulid(now - 3600_000).slice(0, 10) + "0".repeat(16), actor)
    .first<{ n: number }>();
  if ((recent?.n ?? 0) >= SELF_FAILS_PER_HOUR) throw new HttpError(429, "rate_limited", { retry_after: 600 });

  if (!ctEqual(await hashVerifier(body.verifier), key.h)) {
    await auditStmt(env, actor, "key.self_denied", kid, { account: dev.accountId }).run();
    throw new HttpError(403, "key_verifier_mismatch");
  }
  const r = await env.DB.prepare(
    `INSERT INTO device_keys (device_id, key_id, wrapped, proof_hash)
     SELECT ?1, ?2, ?3, ?5 WHERE EXISTS (SELECT 1 FROM devices WHERE id = ?1 AND account_id = ?4 AND revoked_at IS NULL)
       AND EXISTS (SELECT 1 FROM account_keys WHERE key_id = ?2 AND account_id = ?4)
     ON CONFLICT (device_id, key_id) DO NOTHING`,
  )
    .bind(dev.id, kid, wrapped, dev.accountId, key.h)
    .run();
  if ((r.meta.changes ?? 0) !== 1) throw new HttpError(409, "key_already_held");
  await auditStmt(env, actor, "key.self_register", kid, { account: dev.accountId }).run();
  return json({ ok: true }, 201);
}

/**
 * POST /api/keys/:kid/endorsements {endorsed_by, endorsement}: a device that holds BOTH keys records that key `endorsed_by`
 * vouches for key `kid` (DESIGN section 31). The server cannot check the HMAC (it holds no key); it checks that both keys
 * belong to the account, that they differ, that the caller holds both and that the value is 64 lowercase hex characters.
 * A later upload for the same pair replaces the value (devices only ever use what they can verify).
 */
export async function putEndorsement(req: Request, env: Env, dev: DeviceCtx, kid: string): Promise<Response> {
  parseUlid(kid, "invalid_key_id");
  const body = await readJson(req, 4 * 1024);
  const by = parseUlid(body.endorsed_by as string, "invalid_key_id");
  if (typeof body.endorsement !== "string" || !HEX64_RE.test(body.endorsement)) bad("invalid_endorsement");
  if (by === kid) bad("invalid_endorsement");
  const held = await env.DB.prepare(
    `SELECT COUNT(DISTINCT dk.key_id) AS n FROM device_keys dk JOIN account_keys k ON k.key_id = dk.key_id
      WHERE dk.device_id = ?1 AND k.account_id = ?2 AND dk.key_id IN (?3, ?4)`,
  )
    .bind(dev.id, dev.accountId, kid, by)
    .first<{ n: number }>();
  if ((held?.n ?? 0) !== 2) throw new HttpError(403, "key_not_held");
  await env.DB.prepare(
    `INSERT INTO key_endorsements (key_id, endorsed_by, account_id, endorsement, created_by_device, created_at)
     VALUES (?1, ?2, ?3, ?4, ?5, ?6)
     ON CONFLICT (key_id, endorsed_by) DO UPDATE SET endorsement = excluded.endorsement, created_by_device = excluded.created_by_device, created_at = excluded.created_at`,
  )
    .bind(kid, by, dev.accountId, body.endorsement, dev.id, Date.now())
    .run();
  return json({ ok: true }, 201);
}
