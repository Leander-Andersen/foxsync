import type { DeviceCtx } from "./auth";
import type { CommitResult } from "./do";
import {
  HEX64_RE,
  HttpError,
  LAYERS,
  MAX_BLOB_BYTES,
  MAX_CHECK_IDS,
  MAX_COMMIT_BLOBS,
  MAX_COMMIT_BYTES,
  bad,
  blobKey,
  json,
  parseLayer,
  parseUlid,
  readBody,
  readJson,
  ulid,
  validName,
} from "./util";

function profileStub(env: Env, pid: string) {
  let ns: DurableObjectNamespace<import("./do").ProfileDO>;
  try {
    ns = env.PROFILE_DO.jurisdiction("eu");
  } catch (e) {
    // Local workerd (wrangler dev / vitest) does not implement jurisdictions. Only tolerate that in
    // dev mode; in production a failure here must never fall back to an unrestricted namespace.
    if (env.DEV_BYPASS_ACCESS !== "true") throw e;
    ns = env.PROFILE_DO;
  }
  return ns.get(ns.idFromName(pid));
}

async function requireProfile(env: Env, pid: string): Promise<{ id: string; name: string }> {
  const row = await env.DB.prepare("SELECT id, name FROM profiles WHERE id = ?1 AND deleted_at IS NULL")
    .bind(pid)
    .first<{ id: string; name: string }>();
  if (!row) throw new HttpError(404, "profile_not_found");
  return row;
}

// ---- device info ----

export async function me(env: Env, dev: DeviceCtx): Promise<Response> {
  const row = await env.DB.prepare("SELECT id, name, pubkey, created_at, wrapped_key FROM devices WHERE id = ?1")
    .bind(dev.id)
    .first<{ id: string; name: string; pubkey: string; created_at: number; wrapped_key: string | null }>();
  if (!row) throw new HttpError(401, "unauthorized");
  // True once any non-revoked device holds a wrapped master key: the account's master key exists,
  // so a new device must never generate its own.
  const init = await env.DB.prepare("SELECT 1 AS x FROM devices WHERE revoked_at IS NULL AND wrapped_key IS NOT NULL LIMIT 1").first();
  return json({
    device: { id: row.id, name: row.name, pubkey: row.pubkey, created_at: row.created_at },
    wrapped_key: row.wrapped_key,
    account_initialised: init !== null,
  });
}

export async function setWrappedKey(req: Request, env: Env, dev: DeviceCtx, did: string): Promise<Response> {
  parseUlid(did);
  const body = await readJson(req, 16 * 1024);
  const w = body.wrapped;
  // age ciphertext, binary-as-base64 or armored: printable ASCII + newlines only
  if (typeof w !== "string" || w.length < 1 || w.length > 8192 || !/^[\x20-\x7e\r\n]+$/.test(w)) bad("invalid_wrapped");
  const r = await env.DB.prepare(
    "UPDATE devices SET wrapped_key = ?1 WHERE id = ?2 AND revoked_at IS NULL AND wrapped_key IS NULL",
  )
    .bind(w, did)
    .run();
  if ((r.meta.changes ?? 0) === 1) {
    return json({ ok: true });
  }
  const exists = await env.DB.prepare("SELECT wrapped_key FROM devices WHERE id = ?1 AND revoked_at IS NULL")
    .bind(did)
    .first<{ wrapped_key: string | null }>();
  if (!exists) throw new HttpError(404, "device_not_found");
  throw new HttpError(409, "wrapped_key_already_set", { by: dev.id });
}

// ---- profiles ----

export async function listProfiles(env: Env, includeDeleted = false): Promise<Response> {
  const { results: profs } = await env.DB.prepare(
    `SELECT id, name, created_at, deleted_at FROM profiles ${includeDeleted ? "" : "WHERE deleted_at IS NULL"}
      ORDER BY created_at LIMIT 1000`,
  ).all<{ id: string; name: string; created_at: number; deleted_at: number | null }>();
  const { results: heads } = await env.DB.prepare("SELECT profile_id, layer, snapshot_id FROM layer_heads LIMIT 5000").all<{
    profile_id: string;
    layer: string;
    snapshot_id: string;
  }>();
  const byProfile = new Map<string, Record<string, string | null>>();
  for (const h of heads) {
    const m = byProfile.get(h.profile_id) ?? { common: null, firefox: null, waterfox: null };
    m[h.layer] = h.snapshot_id;
    byProfile.set(h.profile_id, m);
  }
  return json({
    profiles: profs.map((p) => ({
      ...(includeDeleted ? p : { id: p.id, name: p.name, created_at: p.created_at }),
      heads: byProfile.get(p.id) ?? { common: null, firefox: null, waterfox: null },
    })),
  });
}

export async function createProfile(req: Request, env: Env, dev: DeviceCtx): Promise<Response> {
  const body = await readJson(req);
  const name = validName(body.name);
  const id = ulid();
  const now = Date.now();
  await env.DB.prepare("INSERT INTO profiles (id, name, created_at, created_by) VALUES (?1, ?2, ?3, ?4)")
    .bind(id, name, now, dev.id)
    .run();
  return json({ id, name, created_at: now }, 201);
}

export async function renameProfile(req: Request, env: Env, pid: string): Promise<Response> {
  parseUlid(pid);
  const body = await readJson(req);
  const name = validName(body.name);
  const r = await env.DB.prepare("UPDATE profiles SET name = ?1 WHERE id = ?2 AND deleted_at IS NULL").bind(name, pid).run();
  if ((r.meta.changes ?? 0) !== 1) throw new HttpError(404, "profile_not_found");
  return json({ id: pid, name });
}

export async function adminPatchProfile(req: Request, env: Env, pid: string): Promise<Response> {
  parseUlid(pid);
  const body = await readJson(req);
  const sets: string[] = [];
  const vals: unknown[] = [];
  if ("name" in body) {
    sets.push(`name = ?${vals.length + 1}`);
    vals.push(validName(body.name));
  }
  if ("deleted" in body) {
    if (typeof body.deleted !== "boolean") bad("invalid_deleted");
    sets.push(`deleted_at = ?${vals.length + 1}`);
    vals.push(body.deleted ? Date.now() : null);
  }
  if (!sets.length) bad("nothing_to_update");
  const r = await env.DB.prepare(`UPDATE profiles SET ${sets.join(", ")} WHERE id = ?${vals.length + 1}`)
    .bind(...vals, pid)
    .run();
  if ((r.meta.changes ?? 0) !== 1) throw new HttpError(404, "profile_not_found");
  return json({ ok: true });
}

export async function getHead(env: Env, pid: string, layerRaw: string): Promise<Response> {
  parseUlid(pid);
  const layer = parseLayer(layerRaw);
  await requireProfile(env, pid);
  const head = await profileStub(env, pid).head(layer);
  return json({ head });
}

export async function adminSetHead(req: Request, env: Env, pid: string, layerRaw: string): Promise<Response> {
  parseUlid(pid);
  const layer = parseLayer(layerRaw);
  const body = await readJson(req);
  const sid = parseUlid(body.snapshot as string, "invalid_snapshot");
  await requireProfile(env, pid);
  const r = await profileStub(env, pid).setHead(pid, layer, sid);
  if (r.status !== "ok") throw new HttpError(404, "unknown_snapshot");
  return json({ head: r.head });
}

// ---- blobs ----

export async function blobsCheck(req: Request, env: Env): Promise<Response> {
  const body = await readJson(req, 128 * 1024);
  const ids = body.ids;
  if (!Array.isArray(ids) || ids.length > MAX_CHECK_IDS) bad("invalid_ids");
  for (const id of ids) if (typeof id !== "string" || !HEX64_RE.test(id)) bad("invalid_ids");
  if (ids.length === 0) return json({ missing: [] });
  const list = JSON.stringify([...new Set(ids as string[])]);
  const [, missing] = await env.DB.batch([
    env.DB.prepare("UPDATE blobs SET last_seen_at = ?1 WHERE id IN (SELECT value FROM json_each(?2))").bind(Date.now(), list),
    env.DB.prepare("SELECT value AS id FROM json_each(?1) WHERE value NOT IN (SELECT id FROM blobs)").bind(list),
  ]);
  return json({ missing: (missing?.results ?? []).map((r) => (r as { id: string }).id) });
}

export async function blobPut(req: Request, env: Env, id: string): Promise<Response> {
  if (!HEX64_RE.test(id)) bad("invalid_blob_id");
  const data = await readBody(req, MAX_BLOB_BYTES);
  if (data.byteLength === 0) bad("empty_blob");
  const key = blobKey(id);
  // Never overwrite: atomic create-if-absent in R2, idempotent for the client.
  const put = await env.BLOBS.put(key, data, { onlyIf: { etagDoesNotMatch: "*" } });
  const now = Date.now();
  await env.DB.prepare(
    `INSERT INTO blobs (id, size, created_at, last_seen_at) VALUES (?1, ?2, ?3, ?3)
     ON CONFLICT (id) DO UPDATE SET last_seen_at = excluded.last_seen_at`,
  )
    .bind(id, data.byteLength, now)
    .run();
  return json({ id, existed: put === null }, put === null ? 200 : 201);
}

export async function blobGet(env: Env, id: string): Promise<Response> {
  if (!HEX64_RE.test(id)) bad("invalid_blob_id");
  const obj = await env.BLOBS.get(blobKey(id));
  if (!obj) throw new HttpError(404, "blob_not_found");
  return new Response(obj.body, {
    headers: {
      "content-type": "application/octet-stream",
      "content-length": String(obj.size),
      etag: obj.httpEtag,
      "cache-control": "private, max-age=31536000, immutable",
    },
  });
}

// ---- commits / snapshots ----

export async function commit(req: Request, env: Env, dev: DeviceCtx, pid: string, layerRaw: string): Promise<Response> {
  parseUlid(pid);
  const layer = parseLayer(layerRaw);
  const body = await readJson(req, MAX_COMMIT_BYTES);

  let base: string | null = null;
  if (body.base !== null && body.base !== undefined) base = parseUlid(body.base as string, "invalid_base");
  let mergeParent: string | null = null;
  if (body.merge_parent !== null && body.merge_parent !== undefined) {
    mergeParent = parseUlid(body.merge_parent as string, "invalid_merge_parent");
  }
  const manifest = body.manifest_blob;
  if (typeof manifest !== "string" || !HEX64_RE.test(manifest)) bad("invalid_manifest_blob");
  const size = body.size;
  if (typeof size !== "number" || !Number.isSafeInteger(size) || size < 0 || size > 2 ** 40) bad("invalid_size");
  const blobs = body.blobs ?? [];
  if (!Array.isArray(blobs) || blobs.length > MAX_COMMIT_BLOBS) bad("invalid_blobs");
  for (const b of blobs) if (typeof b !== "string" || !HEX64_RE.test(b)) bad("invalid_blobs");

  await requireProfile(env, pid);
  const res: CommitResult = await profileStub(env, pid).commit({
    profileId: pid,
    layer,
    deviceId: dev.id,
    base,
    mergeParent,
    manifestBlob: manifest,
    size,
    blobs: blobs as string[],
  });
  if (res.status === "conflict") return json({ error: "conflict", head: res.head }, 409);
  if (res.status === "manifest_missing") throw new HttpError(422, "manifest_blob_missing");
  return json({ id: res.id }, 201);
}

const SNAP_COLS = "id, profile_id, layer, parent_id, merge_parent_id, device_id, created_at, size, manifest_blob";

export async function getSnapshot(env: Env, sid: string): Promise<Response> {
  parseUlid(sid);
  const row = await env.DB.prepare(
    `SELECT ${SNAP_COLS} FROM snapshots WHERE id = ?1 AND profile_id IN (SELECT id FROM profiles WHERE deleted_at IS NULL)`,
  )
    .bind(sid)
    .first();
  if (!row) throw new HttpError(404, "snapshot_not_found");
  return json(row);
}

export async function listSnapshots(env: Env, pid: string, layerRaw: string, url: URL): Promise<Response> {
  parseUlid(pid);
  const layer = parseLayer(layerRaw);
  await requireProfile(env, pid);
  const lim = url.searchParams.get("limit");
  let limit = 50;
  if (lim !== null) {
    if (!/^\d{1,3}$/.test(lim)) bad("invalid_limit");
    limit = Math.min(Math.max(parseInt(lim, 10), 1), 200);
  }
  const { results } = await env.DB.prepare(
    `SELECT ${SNAP_COLS} FROM snapshots WHERE profile_id = ?1 AND layer = ?2 ORDER BY created_at DESC, id DESC LIMIT ?3`,
  )
    .bind(pid, layer, limit)
    .all();
  return json({ snapshots: results });
}

export { LAYERS };
