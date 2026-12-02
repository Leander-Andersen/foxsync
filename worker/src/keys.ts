import type { DeviceCtx } from "./auth";
import { HttpError, bad, json, parseUlid, readJson } from "./util";

/** age ciphertext, binary-as-base64 or armored: printable ASCII + newlines only. */
export function validWrapped(w: unknown): string {
  if (typeof w !== "string" || w.length < 1 || w.length > 8192 || !/^[\x20-\x7e\r\n]+$/.test(w)) bad("invalid_wrapped");
  return w;
}

/** GET /api/me: device, account and the wrapped keys this device holds. */
export async function me(env: Env, dev: DeviceCtx): Promise<Response> {
  const [d, a, keys, all] = await env.DB.batch([
    env.DB.prepare("SELECT id, name, pubkey, created_at FROM devices WHERE id = ?1").bind(dev.id),
    env.DB.prepare("SELECT id, name, primary_key_id FROM accounts WHERE id = ?1").bind(dev.accountId),
    env.DB.prepare("SELECT key_id, wrapped FROM device_keys WHERE device_id = ?1 ORDER BY key_id").bind(dev.id),
    env.DB.prepare("SELECT key_id FROM account_keys WHERE account_id = ?1 ORDER BY key_id").bind(dev.accountId),
  ]);
  const device = d?.results[0] as { id: string; name: string; pubkey: string; created_at: number } | undefined;
  const acc = a?.results[0] as { id: string; name: string; primary_key_id: string | null } | undefined;
  if (!device || !acc) throw new HttpError(401, "unauthorized");
  return json({
    device,
    account: {
      id: acc.id,
      name: acc.name,
      primary_key_id: acc.primary_key_id,
      has_key: acc.primary_key_id !== null,
      key_ids: (all?.results ?? []).map((r) => (r as { key_id: string }).key_id),
    },
    keys: keys?.results ?? [],
  });
}

/** POST /api/keys {key_id, wrapped}: the account's first key, wrapped for the calling device. 409 if one exists. */
export async function createFirstKey(req: Request, env: Env, dev: DeviceCtx): Promise<Response> {
  const body = await readJson(req, 16 * 1024);
  const keyId = parseUlid(body.key_id as string, "invalid_key_id");
  const wrapped = validWrapped(body.wrapped);
  const now = Date.now();
  let res;
  try {
    // One transaction. The first statement only inserts when the account has no key at all, so two devices
    // racing to be "first" cannot both win.
    res = await env.DB.batch([
      env.DB.prepare(
        `INSERT INTO account_keys (key_id, account_id, created_at, created_by_device)
         SELECT ?1, ?2, ?3, ?4 WHERE NOT EXISTS (SELECT 1 FROM account_keys WHERE account_id = ?2)
           AND EXISTS (SELECT 1 FROM devices WHERE id = ?4 AND account_id = ?2 AND revoked_at IS NULL)`,
      ).bind(keyId, dev.accountId, now, dev.id),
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
