import { addUsage, tallyOf, type Tally } from "./meter";
import { devBypassEnabled } from "./access";
import type { DeviceCtx } from "./auth";
import type { CommitInput, CommitResult, SetHeadResult } from "./do";
import { requireCommitFloor } from "./target";
import { checkCommits, checkStorage, countCommit, quotaExceeded } from "./quota";
import {
  HEX64_RE,
  agentKnowsChromium,
  layerFitsFamily,
  HttpError,
  LAYERS,
  MAX_BLOB_BYTES,
  MAX_CHECK_IDS,
  MAX_COMMIT_BLOBS,
  MAX_COMMIT_BYTES,
  PROFILE_FAMILIES,
  auditStmt,
  bad,
  blobKey,
  guard,
  guardedBatch,
  json,
  parseLayer,
  type Layer,
  parseUlid,
  readBody,
  readJson,
  ulid,
  validName,
} from "./util";


export function profileStub(env: Env, pid: string) {
  let ns: DurableObjectNamespace<import("./do").ProfileDO>;
  try {
    ns = env.PROFILE_DO.jurisdiction("eu");
  } catch (e) {
    // Local workerd (wrangler dev / vitest) does not implement jurisdictions. Only tolerate that in
    // dev mode; in production a failure here must never fall back to an unrestricted namespace.
    if (!devBypassEnabled(env)) throw e;
    ns = env.PROFILE_DO;
  }
  return ns.get(ns.idFromName(pid));
}

/** The same object as the server calls it: what each call used is added to the request's count (meter.ts). */
export function profileCalls(env: Env, pid: string) {
  const stub = profileStub(env, pid);
  // each call is one request to the object; its own count comes back with the answer
  const counted = async <R extends { usage: Tally }>(call: () => Promise<R>): Promise<Omit<R, "usage">> => {
    const t = tallyOf(env);
    const from = Date.now();
    const { usage, ...res } = await call();
    if (t) {
      addUsage(t, usage);
      t.do_requests++;
      t.do_ms += Date.now() - from; // the object is billed for the time it is awake: estimated by the time the call took
      t.calls++;
    }
    return res;
  };
  return {
    commit: (input: CommitInput) => counted(async () => await stub.commit(input)) as Promise<CommitResult>,
    setHead: (profileId: string, layer: Layer, snapshotId: string) => counted(async () => await stub.setHead(profileId, layer, snapshotId)) as Promise<SetHeadResult>,
    forget: async () => void (await counted(async () => await stub.forget())),
    purge: async () => void (await counted(async () => await stub.purge())),
  };
}

async function requireProfile(env: Env, accountId: string, pid: string, allowDeleted = false): Promise<{ id: string; name: string }> {
  const row = await env.DB.prepare(
    `SELECT id, name FROM profiles WHERE id = ?1 AND account_id = ?2${allowDeleted ? "" : " AND deleted_at IS NULL"}`,
  )
    .bind(pid, accountId)
    .first<{ id: string; name: string }>();
  if (!row) throw new HttpError(404, "profile_not_found");
  return row;
}

// ---- profiles ----

/** Every layer with no head yet (the shape of `heads` in the profile list). */
function emptyHeads(): Record<string, string | null> {
  const m: Record<string, string | null> = {};
  for (const l of LAYERS) m[l] = null;
  return m;
}

export async function listProfiles(env: Env, accountId: string, includeDeleted = false, agentVersion?: string | null): Promise<Response> {
  const { results: profs } = await env.DB.prepare(
    `SELECT id, name, key_id, created_at, deleted_at, family FROM profiles
      WHERE account_id = ?1 ${includeDeleted ? "" : "AND deleted_at IS NULL"} ORDER BY created_at LIMIT 1000`,
  )
    .bind(accountId)
    .all<{ id: string; name: string; key_id: string | null; created_at: number; deleted_at: number | null; family: string | null }>();
  const { results: heads } = await env.DB.prepare(
    `SELECT h.profile_id AS profile_id, h.layer AS layer, h.snapshot_id AS snapshot_id
       FROM layer_heads h JOIN profiles p ON p.id = h.profile_id WHERE p.account_id = ?1 LIMIT 5000`,
  )
    .bind(accountId)
    .all<{ profile_id: string; layer: string; snapshot_id: string }>();
  const byProfile = new Map<string, Record<string, string | null>>();
  for (const h of heads) {
    const m = byProfile.get(h.profile_id) ?? emptyHeads();
    m[h.layer] = h.snapshot_id;
    byProfile.set(h.profile_id, m);
  }
  // a device that does not know the Chromium family does not see those profiles (agentVersion undefined = the web app)
  const visible = agentVersion === undefined ? profs : profs.filter((p) => p.family !== "chromium" || agentKnowsChromium(agentVersion));
  return json({
    profiles: visible.map((p) => ({
      ...(includeDeleted ? p : { id: p.id, name: p.name, key_id: p.key_id, created_at: p.created_at }),
      family: p.family ?? "gecko",
      heads: byProfile.get(p.id) ?? emptyHeads(),
    })),
  });
}

/**
 * Device: the profiles of this account that were soft deleted (id, name, deleted_at only). A computer that
 * had one linked uses it to say when the profile was deleted. Devices can read this but never delete or
 * restore: that stays with the signed-in user (PATCH /app/api/profiles/:pid).
 */
export async function listDeletedProfiles(env: Env, accountId: string): Promise<Response> {
  const { results } = await env.DB.prepare(
    "SELECT id, name, deleted_at FROM profiles WHERE account_id = ?1 AND deleted_at IS NOT NULL ORDER BY deleted_at DESC LIMIT 500",
  )
    .bind(accountId)
    .all<{ id: string; name: string; deleted_at: number }>();
  return json({ profiles: results });
}

export async function createProfile(req: Request, env: Env, dev: DeviceCtx): Promise<Response> {
  const body = await readJson(req);
  const name = validName(body.name);
  let keyId: string | null = null;
  if (body.key_id !== undefined && body.key_id !== null) keyId = parseUlid(body.key_id as string, "invalid_key_id");
  const acc = await env.DB.prepare("SELECT primary_key_id FROM accounts WHERE id = ?1")
    .bind(dev.accountId)
    .first<{ primary_key_id: string | null }>();
  keyId ??= acc?.primary_key_id ?? null;
  if (!keyId) throw new HttpError(409, "account_has_no_key");
  let family: string | null = null; // NULL = the Firefox family ("gecko")
  if (body.family !== undefined && body.family !== null) {
    if (typeof body.family !== "string" || !(PROFILE_FAMILIES as readonly string[]).includes(body.family)) bad("invalid_family");
    if (body.family !== "gecko") family = body.family;
  }
  const id = ulid();
  const now = Date.now();
  // The account is taken from the device row at write time and must still match the one authenticated with
  // (an account merge in between fails closed), and the key must belong to that account.
  const r = await env.DB.prepare(
    `INSERT INTO profiles (id, name, created_at, created_by, account_id, key_id, family)
     SELECT ?1, ?2, ?3, d.id, d.account_id, ?5, ?7 FROM devices d
      WHERE d.id = ?4 AND d.account_id = ?6 AND d.revoked_at IS NULL
        AND EXISTS (SELECT 1 FROM account_keys k WHERE k.key_id = ?5 AND k.account_id = ?6)`,
  )
    .bind(id, name, now, dev.id, keyId, dev.accountId, family)
    .run();
  if ((r.meta.changes ?? 0) !== 1) {
    if (body.key_id !== undefined && body.key_id !== null) throw new HttpError(400, "unknown_key_id");
    throw new HttpError(409, "conflict_retry");
  }
  return json({ id, name, key_id: keyId, created_at: now, family: family ?? "gecko" }, 201);
}

export async function renameProfile(req: Request, env: Env, accountId: string, pid: string): Promise<Response> {
  parseUlid(pid);
  const body = await readJson(req);
  const name = validName(body.name);
  const r = await env.DB.prepare("UPDATE profiles SET name = ?1 WHERE id = ?2 AND account_id = ?3 AND deleted_at IS NULL")
    .bind(name, pid, accountId)
    .run();
  if ((r.meta.changes ?? 0) !== 1) throw new HttpError(404, "profile_not_found");
  return json({ id: pid, name });
}

/**
 * GUI: rename and/or soft delete/undelete, inside the caller's account. Every real change is audit logged
 * (profile.rename / profile.delete / profile.undelete, target = profile id) in the same batch as the update.
 */
export async function userPatchProfile(req: Request, env: Env, accountId: string, pid: string, actorEmail: string): Promise<Response> {
  parseUlid(pid);
  const body = await readJson(req);
  let newName: string | null = null;
  let newDeleted: boolean | null = null;
  if ("name" in body) newName = validName(body.name);
  if ("deleted" in body) {
    if (typeof body.deleted !== "boolean") bad("invalid_deleted");
    newDeleted = body.deleted;
  }
  if (newName === null && newDeleted === null) bad("nothing_to_update");
  const prev = await env.DB.prepare("SELECT name, deleted_at FROM profiles WHERE id = ?1 AND account_id = ?2")
    .bind(pid, accountId)
    .first<{ name: string; deleted_at: number | null }>();
  if (!prev) throw new HttpError(404, "profile_not_found");
  const name = newName ?? prev.name;
  const deletedAt = newDeleted === null ? prev.deleted_at : newDeleted ? (prev.deleted_at ?? Date.now()) : null;
  const audits: D1PreparedStatement[] = [];
  if (newName !== null && newName !== prev.name) {
    audits.push(auditStmt(env, actorEmail, "profile.rename", pid, { name: newName, previous_name: prev.name }));
  }
  if (newDeleted !== null && newDeleted !== (prev.deleted_at !== null)) {
    audits.push(
      auditStmt(env, actorEmail, newDeleted ? "profile.delete" : "profile.undelete", pid, {
        name,
        previous_name: prev.name,
        previous_deleted_at: prev.deleted_at,
      }),
    );
  }
  // The guard fails the whole batch (409 conflict_retry) if the row changed since it was read, so the audit
  // detail always matches what was really replaced.
  await guardedBatch(env, [
    guard(env, "EXISTS (SELECT 1 FROM profiles WHERE id = ?1 AND account_id = ?2 AND name = ?3 AND deleted_at IS ?4)", pid, accountId, prev.name, prev.deleted_at),
    env.DB.prepare("UPDATE profiles SET name = ?1, deleted_at = ?2 WHERE id = ?3 AND account_id = ?4").bind(name, deletedAt, pid, accountId),
    ...audits,
  ]);
  return json({ ok: true });
}

export async function getHead(env: Env, accountId: string, pid: string, layerRaw: string): Promise<Response> {
  parseUlid(pid);
  const layer = parseLayer(layerRaw);
  await requireProfile(env, accountId, pid);
  // PF-5: read the D1 mirror, not the Durable Object. The DO writes layer_heads (in the same batch as the snapshot row)
  // before it moves its own head and always inside its serial chain, so D1 is never behind the DO; a reader can see a
  // new head a few ms before the committing device gets its answer, which is harmless (the snapshot is complete).
  // Writers still compare-and-swap in the DO (do.ts), which also repairs its head from D1 if a crash left it behind.
  const row = await env.DB.prepare("SELECT snapshot_id FROM layer_heads WHERE profile_id = ?1 AND layer = ?2").bind(pid, layer).first<{ snapshot_id: string }>();
  return json({ head: row?.snapshot_id ?? null });
}

/** The value ALLOW_HEAD_MOVE must have for the head route to work: only the local test setups set it (never wrangler.toml). */
export const HEAD_MOVE_CONFIRM = "this-is-a-local-test-server";

// Moving a head back to an older snapshot brings that snapshot's old conflict lists back, and devices refuse a head older
// than one they have seen (DESIGN 31), so a version is made current from a device instead (DESIGN 43). The route is
// gone (410) everywhere except the local test servers that use it to simulate a hostile or old server.
export async function userSetHead(req: Request, env: Env, accountId: string, pid: string, layerRaw: string, actorEmail: string): Promise<Response> {
  if (env.ALLOW_HEAD_MOVE !== HEAD_MOVE_CONFIRM || !devBypassEnabled(env)) {
    throw new HttpError(410, "gone", { message: "Moving a head is no longer possible; make a version current from a computer (foxsync make-current)." });
  }
  parseUlid(pid);
  const layer = parseLayer(layerRaw);
  const body = await readJson(req);
  const sid = parseUlid(body.snapshot as string, "invalid_snapshot");
  await requireProfile(env, accountId, pid);
  const before = (await env.DB.prepare("SELECT snapshot_id FROM layer_heads WHERE profile_id = ?1 AND layer = ?2").bind(pid, layer).first<{ snapshot_id: string }>())?.snapshot_id ?? null;
  const r = await profileCalls(env, pid).setHead(pid, layer, sid);
  if (r.status !== "ok") throw new HttpError(404, "unknown_snapshot");
  await auditStmt(env, actorEmail, "profile.set_head", pid, { layer, snapshot: sid, previous: before ?? null }).run();
  return json({ head: r.head });
}

// ---- blobs (scoped by blob_owners) ----

export async function blobsCheck(req: Request, env: Env, accountId: string): Promise<Response> {
  const body = await readJson(req, 128 * 1024);
  const ids = body.ids;
  if (!Array.isArray(ids) || ids.length > MAX_CHECK_IDS) bad("invalid_ids");
  for (const id of ids) if (typeof id !== "string" || !HEX64_RE.test(id)) bad("invalid_ids");
  if (ids.length === 0) return json({ missing: [] });
  const list = JSON.stringify([...new Set(ids as string[])]);
  // A blob another account holds counts as missing for this one: ownership, not existence, decides.
  const [, missing] = await env.DB.batch([
    env.DB.prepare(
      `UPDATE blobs SET last_seen_at = ?1 WHERE id IN
         (SELECT blob_id FROM blob_owners WHERE account_id = ?3 AND blob_id IN (SELECT value FROM json_each(?2)))`,
    ).bind(Date.now(), list, accountId),
    env.DB.prepare(
      "SELECT value AS id FROM json_each(?1) WHERE value NOT IN (SELECT blob_id FROM blob_owners WHERE account_id = ?2)",
    ).bind(list, accountId),
  ]);
  return json({ missing: (missing?.results ?? []).map((r) => (r as { id: string }).id) });
}

export function bytesEqual(a: Uint8Array, b: Uint8Array): boolean {
  if (a.byteLength !== b.byteLength) return false;
  let diff = 0;
  for (let i = 0; i < a.byteLength; i++) diff |= a[i]! ^ b[i]!;
  return diff === 0;
}

/** SQL: the blobs row `b` has an owner or a snapshot names it. Only a row without either may be replaced. */
export const heldSql = (b: string) =>
  `(EXISTS (SELECT 1 FROM blob_owners o WHERE o.blob_id = ${b}.id)
    OR EXISTS (SELECT 1 FROM snapshot_blobs sb WHERE sb.blob_id = ${b}.id AND sb.dead = 0)
    OR EXISTS (SELECT 1 FROM snapshots s WHERE s.manifest_blob = ${b}.id))`;

/**
 * The created_at an upload puts on a row it inserts or takes, and by which it knows the row as its own: only the last
 * upload to take a row may become the owner of its object. The fraction stays: whole milliseconds drawn from a minute
 * agreed for two racing uploads about once in 30000 times, and the first then owned the other's bytes.
 */
export const uploadToken = (now: number) => now - Math.random() * 60_000;

/**
 * Take a blob nobody holds, before looking at or writing its object: add its row, or move an abandoned row to `token`.
 * With the row in place the orphan sweep (gc.ts) leaves the object alone. False: the blob is held or being deleted.
 */
export async function takeBlob(env: Env, id: string, size: number, token: number, now: number): Promise<boolean> {
  const r = await env.DB.prepare(
    `INSERT INTO blobs (id, size, created_at, last_seen_at) VALUES (?1, ?2, ?3, ?4)
     ON CONFLICT (id) DO UPDATE SET size = excluded.size, created_at = excluded.created_at, last_seen_at = excluded.last_seen_at
       WHERE blobs.deleting = 0 AND NOT ${heldSql("blobs")}`,
  )
    .bind(id, size, token, now)
    .run();
  return r.meta.changes === 1;
}

// WS-11: the GC is deleting this blob right now (it marks the row first). Nobody may start to own it until that is over.
const blobBusy = () => new HttpError(503, "blob_busy", { retry_after: 5 });

export async function blobPut(req: Request, env: Env, accountId: string, id: string): Promise<Response> {
  if (!HEX64_RE.test(id)) bad("invalid_blob_id");
  const data = await readBody(req, MAX_BLOB_BYTES);
  if (data.byteLength === 0) bad("empty_blob");
  // once more when another upload of the same id got in between, then the client is told to come back
  const res = (await storeBlob(env, accountId, id, data)) ?? (await storeBlob(env, accountId, id, data));
  if (!res) throw blobBusy();
  return res;
}

/** One try of blobPut; null when another upload of this id got in between. */
async function storeBlob(env: Env, accountId: string, id: string, data: Uint8Array): Promise<Response | null> {
  const key = blobKey(id);
  const row0 = await env.DB.prepare(`SELECT deleting, ${heldSql("blobs")} AS held FROM blobs WHERE id = ?1`)
    .bind(id)
    .first<{ deleting: number; held: number }>();
  if (row0?.deleting === 1) throw blobBusy();
  // Storage quota (0.8.0): a blob the account already owns is a free re-send; anything else must fit.
  const ownedAlready = (await env.DB.prepare("SELECT 1 AS x FROM blob_owners WHERE account_id = ?1 AND blob_id = ?2").bind(accountId, id).first()) !== null;
  await checkStorage(env, accountId, data.byteLength, ownedAlready);
  const now = Date.now();
  const token = uploadToken(now);
  const create = () => env.BLOBS.put(key, data, { onlyIf: { etagDoesNotMatch: "*" } });
  // A row that nothing holds is what an interrupted upload left: it is taken over, and its object replaced. That object
  // is looked at BEFORE the row is taken: an upload that takes the row over from this one and finishes looked before it
  // did, so whatever it wrote is not what was seen here, and the conditional write below leaves it alone.
  let took = false;
  let seen: R2Object | null = null;
  if (row0 && !row0.held) {
    seen = await env.BLOBS.head(key);
    took = await takeBlob(env, id, data.byteLength, token, now);
    if (!took) return null;
  }
  let put: R2Object | null = null;
  try {
    // Never overwrite a registered blob: atomic create-if-absent in R2, idempotent for the client.
    if (!took) put = await create();
    // An object with no blobs row is garbage of a request that never registered it.
    if (put === null && !row0) {
      seen = await env.BLOBS.head(key);
      took = await takeBlob(env, id, data.byteLength, token, now);
      if (!took && (await env.DB.prepare("SELECT deleting FROM blobs WHERE id = ?1").bind(id).first<{ deleting: number }>())?.deleting === 1) throw blobBusy();
    }
    if (took) {
      // Nobody's object: the fresh ciphertext replaces it, but only the one that was looked at.
      put = seen ? await env.BLOBS.put(key, data, { onlyIf: { etagMatches: seen.etag } }) : await create();
      if (put === null) return null;
    } else if (put === null) {
      // The object exists and is registered. Its owner may re-send it freely. Anyone else may only "claim" it by sending
      // the identical bytes (age ciphertext is randomised, so that proves they hold the object), otherwise a
      // known id would be enough to gain read access to somebody else's blob.
      const owner = await env.DB.prepare("SELECT 1 AS x FROM blob_owners WHERE account_id = ?1 AND blob_id = ?2")
        .bind(accountId, id)
        .first();
      if (!owner) {
        const obj = await env.BLOBS.get(key);
        if (!obj) throw new HttpError(409, "blob_conflict");
        const stored = new Uint8Array(await obj.arrayBuffer());
        if (!bytesEqual(stored, data)) throw new HttpError(409, "blob_conflict");
      }
    }
  } catch (e) {
    // the row taken for this upload is given back; if that fails too, the next upload takes it over
    if (took) {
      await env.DB.prepare(`DELETE FROM blobs WHERE id = ?1 AND created_at = ?2 AND deleting = 0 AND NOT ${heldSql("blobs")}`)
        .bind(id, token)
        .run()
        .catch(() => {});
    }
    throw e;
  }
  const size = put === null ? data.byteLength : put.size;
  // A row this upload inserted or took must still be its own: else another upload may have replaced the object.
  const needsToken = took || (!row0 && put !== null);
  // Both writes are conditional on the row not being marked by the GC meanwhile (the GC marks inside its own batch).
  await env.DB.batch([
    env.DB.prepare(
      `INSERT INTO blobs (id, size, created_at, last_seen_at) VALUES (?1, ?2, ?3, ?4)
       ON CONFLICT (id) DO UPDATE SET last_seen_at = excluded.last_seen_at WHERE blobs.deleting = 0`,
    ).bind(id, size, token, now),
    // the account may have been merged away meanwhile: then there is nobody to own it
    env.DB.prepare(
      `INSERT OR IGNORE INTO blob_owners (account_id, blob_id)
       SELECT ?1, ?2 WHERE EXISTS (SELECT 1 FROM accounts WHERE id = ?1 AND deleting_at IS NULL)
          AND EXISTS (SELECT 1 FROM blobs WHERE id = ?2 AND deleting = 0 AND (?3 = 0 OR created_at = ?4))`,
    ).bind(accountId, id, needsToken ? 1 : 0, token),
    // running storage counter: only when the ownership row above was really added (changes() is that insert's)
    env.DB.prepare("UPDATE accounts SET used_bytes = used_bytes + ?1 WHERE id = ?2 AND changes() = 1").bind(size, accountId),
  ]);
  const row1 = await env.DB.prepare(
    "SELECT deleting, EXISTS (SELECT 1 FROM blob_owners o WHERE o.account_id = ?2 AND o.blob_id = ?1) AS mine FROM blobs WHERE id = ?1",
  )
    .bind(id, accountId)
    .first<{ deleting: number; mine: number }>();
  if (row1?.deleting === 1) throw blobBusy();
  if (needsToken && !row1?.mine) return null;
  return json({ id, existed: put === null }, put === null ? 200 : 201);
}

export async function blobGet(env: Env, accountId: string, id: string): Promise<Response> {
  if (!HEX64_RE.test(id)) bad("invalid_blob_id");
  const owner = await env.DB.prepare("SELECT 1 AS x FROM blob_owners WHERE account_id = ?1 AND blob_id = ?2")
    .bind(accountId, id)
    .first();
  if (!owner) throw new HttpError(404, "blob_not_found");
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

/** Number of ids in `ids` the account does not own. */
async function notOwned(env: Env, accountId: string, ids: string[]): Promise<number> {
  let missing = 0;
  for (let i = 0; i < ids.length; i += 1000) {
    const row = await env.DB.prepare(
      `SELECT COUNT(*) AS n FROM json_each(?1) j
        WHERE NOT EXISTS (SELECT 1 FROM blob_owners o WHERE o.account_id = ?2 AND o.blob_id = j.value)`,
    )
      .bind(JSON.stringify(ids.slice(i, i + 1000)), accountId)
      .first<{ n: number }>();
    missing += row?.n ?? 0;
  }
  return missing;
}

// ---- commits / snapshots ----

export async function commit(req: Request, env: Env, dev: DeviceCtx, pid: string, layerRaw: string): Promise<Response> {
  await requireCommitFloor(env, dev, req.headers.get("user-agent"));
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

  await requireProfile(env, dev.accountId, pid);
  const fam = (await env.DB.prepare("SELECT family FROM profiles WHERE id = ?1").bind(pid).first<{ family: string | null }>())?.family ?? null;
  if (fam === "chromium" && !agentKnowsChromium(dev.agentVersion)) throw new HttpError(403, "agent_too_old_for_profile");
  if (!layerFitsFamily(layer, fam)) bad("layer_not_for_profile_family");
  await checkCommits(env, dev.accountId); // 0.8.0 daily commit quota
  // Everything a snapshot references must be a blob of this account.
  if ((await notOwned(env, dev.accountId, [manifest])) > 0) throw new HttpError(422, "manifest_blob_missing");
  if ((await notOwned(env, dev.accountId, [...new Set(blobs as string[])])) > 0) throw new HttpError(422, "blob_not_owned");
  // an upload is a use of the profile's key: remembered after retention has folded the version away (DESIGN section 93)
  await env.DB.prepare("INSERT OR IGNORE INTO key_signs (key_id, device_id) SELECT key_id, ?2 FROM profiles WHERE id = ?1 AND key_id IS NOT NULL").bind(pid, dev.id).run();
  const res: CommitResult = await profileCalls(env, pid).commit({
    profileId: pid,
    layer,
    deviceId: dev.id,
    base,
    mergeParent,
    manifestBlob: manifest,
    size,
    blobs: blobs as string[],
  });
  if (res.status === "gone") throw new HttpError(404, "profile_not_found");
  if (res.status === "conflict") return json({ error: "conflict", head: res.head }, 409);
  if (res.status === "manifest_missing") throw new HttpError(422, "manifest_blob_missing");
  if (res.status === "snapshot_rows_exceeded") throw quotaExceeded("snapshot_rows", res.limit, res.used);
  await countCommit(env, dev.accountId);
  return json({ id: res.id }, 201);
}

const SNAP_COLS = "s.id AS id, s.profile_id AS profile_id, s.layer AS layer, s.parent_id AS parent_id, s.merge_parent_id AS merge_parent_id, s.device_id AS device_id, s.created_at AS created_at, s.size AS size, s.manifest_blob AS manifest_blob";

export async function getSnapshot(env: Env, accountId: string, sid: string): Promise<Response> {
  parseUlid(sid);
  const row = await env.DB.prepare(
    `SELECT ${SNAP_COLS} FROM snapshots s JOIN profiles p ON p.id = s.profile_id
      WHERE s.id = ?1 AND p.account_id = ?2 AND p.deleted_at IS NULL`,
  )
    .bind(sid, accountId)
    .first();
  if (!row) throw new HttpError(404, "snapshot_not_found");
  return json(row);
}

export { LAYERS };
