/**
 * Many blobs per request, for the device API. A frame is 32 bytes of blob id, a 4 byte big-endian length and that many
 * bytes. Ownership, claiming, the GC mark and the quota follow blobPut / blobGet (profiles.ts).
 */
import { bytesEqual, reserveBlob } from "./profiles";
import { quotaExceeded, storageRoom, storageStmt, type StorageRow } from "./quota";
import { HEX64_RE, MAX_BLOB_BYTES, MAX_BUNDLE_BLOBS, MAX_BUNDLE_BYTES, bad, blobKey, json, readJson } from "./util";

const HEADER_BYTES = 36;
/** Length of the frame for a blob that is not there (or not this account's): no bytes follow. */
const MISSING = 0xffffffff;
/** R2 objects in flight, which is also how many blobs one request keeps in memory. */
const R2_PARALLEL = 6;

function frameHeader(id: string, length: number): Uint8Array {
  const h = new Uint8Array(HEADER_BYTES);
  for (let i = 0; i < 32; i++) h[i] = parseInt(id.slice(2 * i, 2 * i + 2), 16);
  new DataView(h.buffer).setUint32(32, length);
  return h;
}

export async function bundleGet(req: Request, env: Env, accountId: string): Promise<Response> {
  const body = await readJson(req);
  const raw = body.ids;
  if (!Array.isArray(raw) || raw.length < 1 || raw.length > MAX_BUNDLE_BLOBS) bad("invalid_ids");
  for (const id of raw) if (typeof id !== "string" || !HEX64_RE.test(id)) bad("invalid_ids");
  const ids = raw as string[];
  if (new Set(ids).size !== ids.length) bad("invalid_ids");
  const { results } = await env.DB.prepare(
    "SELECT blob_id FROM blob_owners WHERE account_id = ?1 AND blob_id IN (SELECT value FROM json_each(?2))",
  )
    .bind(accountId, JSON.stringify(ids))
    .all<{ blob_id: string }>();
  const owned = new Set(results.map((r) => r.blob_id));

  const fetchBlob = async (id: string): Promise<Uint8Array | null> => {
    if (!owned.has(id)) return null;
    const obj = await env.BLOBS.get(blobKey(id));
    return obj ? new Uint8Array(await obj.arrayBuffer()) : null;
  };
  const ahead: Promise<Uint8Array | null>[] = [];
  let started = 0;
  let sent = 0;
  const stream = new ReadableStream<Uint8Array>(
    {
      // one frame per pull, and nothing is pulled before the client takes the last one
      async pull(controller) {
        while (ahead.length < R2_PARALLEL && started < ids.length) {
          const p = fetchBlob(ids[started++]!);
          p.catch(() => {}); // it is awaited in its turn, which errors the stream
          ahead.push(p);
        }
        const data = await ahead.shift()!;
        controller.enqueue(frameHeader(ids[sent++]!, data ? data.byteLength : MISSING));
        if (data?.byteLength) controller.enqueue(data);
        if (sent === ids.length) controller.close();
      },
    },
    { highWaterMark: 0 },
  );
  return new Response(stream, { headers: { "content-type": "application/octet-stream" } });
}

/** The frames of a request body, one at a time; only the current chunk and the current frame are held. */
async function* readFrames(req: Request): AsyncGenerator<{ id: string; data: Uint8Array }> {
  const cl = req.headers.get("content-length");
  if (cl !== null && (!/^\d+$/.test(cl) || Number(cl) > MAX_BUNDLE_BYTES)) bad("payload_too_large", 413);
  if (!req.body) bad("invalid_bundle");
  const reader = req.body.getReader();
  let chunk = new Uint8Array(0);
  let total = 0;
  /** Fill `out` from the stream; returns how much of it was filled (less only at the end of the body). */
  const fill = async (out: Uint8Array): Promise<number> => {
    let off = 0;
    while (off < out.byteLength) {
      if (chunk.byteLength === 0) {
        const { done, value } = await reader.read();
        if (done) break;
        total += value.byteLength;
        if (total > MAX_BUNDLE_BYTES) bad("payload_too_large", 413);
        chunk = value;
        continue;
      }
      const n = Math.min(chunk.byteLength, out.byteLength - off);
      out.set(chunk.subarray(0, n), off);
      chunk = chunk.subarray(n);
      off += n;
    }
    return off;
  };
  const seen = new Set<string>();
  try {
    for (;;) {
      const header = new Uint8Array(HEADER_BYTES);
      const got = await fill(header);
      if (got === 0 && seen.size > 0) return;
      if (got !== HEADER_BYTES) bad("invalid_bundle");
      let id = "";
      for (let i = 0; i < 32; i++) id += header[i]!.toString(16).padStart(2, "0");
      const length = new DataView(header.buffer).getUint32(32);
      if (length < 1 || length > MAX_BLOB_BYTES || seen.has(id) || seen.size === MAX_BUNDLE_BLOBS) bad("invalid_bundle");
      seen.add(id);
      const data = new Uint8Array(length);
      if ((await fill(data)) !== length) bad("invalid_bundle");
      yield { id, data };
    }
  } finally {
    await reader.cancel().catch(() => {});
  }
}

interface Sent {
  id: string;
  size: number;
  /** created: this request wrote the object. same: it was there with these bytes. other: there with other bytes. skipped: not written, no room. */
  object: "created" | "same" | "other" | "skipped";
}

export async function bundlePut(req: Request, env: Env, accountId: string): Promise<Response> {
  const reserved: string[] = [];
  try {
    return await storeBundle(req, env, accountId, reserved);
  } finally {
    // Rows reserved for orphans that nobody came to own (a refused or broken bundle) are taken back: left in place, the
    // id could not be uploaded with other bytes until the GC collected it. The object is new, so the sweep leaves it.
    if (reserved.length) {
      await env.DB.prepare(
        `DELETE FROM blobs WHERE deleting = 0 AND id IN (SELECT value FROM json_each(?1))
           AND NOT EXISTS (SELECT 1 FROM blob_owners o WHERE o.blob_id = blobs.id)`,
      )
        .bind(JSON.stringify(reserved))
        .run();
    }
  }
}

async function storeBundle(req: Request, env: Env, accountId: string, reserved: string[]): Promise<Response> {
  // The body is written to R2 as it arrives, before it is known which blobs the account owns already. New objects are
  // by definition not owned, so they may never add up to more than the room left: else refused requests could fill R2.
  const before = storageRoom(await storageStmt(env, accountId).first<StorageRow>());
  let creating = 0;

  const store = async (id: string, data: Uint8Array): Promise<Sent["object"]> => {
    const key = blobKey(id);
    const size = data.byteLength;
    if (before && before.used + creating + size > before.limit) return "skipped";
    creating += size;
    // Never overwrite a registered blob: atomic create-if-absent in R2.
    if ((await env.BLOBS.put(key, data, { onlyIf: { etagDoesNotMatch: "*" } })) !== null) return "created";
    creating -= size;
    // An object with no blobs row is garbage of a request that never registered it: the fresh ciphertext replaces it.
    // The row comes first: with it in place the orphan sweep (gc.ts) cannot remove what is written here.
    if (await reserveBlob(env, id, size, Date.now())) {
      reserved.push(id);
      creating += size;
      await env.BLOBS.put(key, data);
      return "created";
    }
    const obj = await env.BLOBS.get(key);
    return obj && bytesEqual(new Uint8Array(await obj.arrayBuffer()), data) ? "same" : "other";
  };

  const sent: Sent[] = [];
  const running = new Set<Promise<void>>();
  let failed: { error: unknown } | null = null;
  try {
    for await (const { id, data } of readFrames(req)) {
      const s: Sent = { id, size: data.byteLength, object: "skipped" };
      sent.push(s);
      const task: Promise<void> = store(id, data)
        .then((o) => void (s.object = o))
        .catch((error) => void (failed ??= { error }))
        .finally(() => running.delete(task));
      running.add(task);
      if (running.size >= R2_PARALLEL) await Promise.race(running);
      if (failed) break;
    }
  } finally {
    await Promise.all(running);
  }
  if (failed) throw (failed as { error: unknown }).error;

  const now = Date.now();
  const ids = JSON.stringify(sent.map((s) => s.id));
  const sameIds = JSON.stringify(sent.filter((s) => s.object === "same" || s.object === "created").map((s) => s.id));
  const [, rows, account] = await env.DB.batch([
    // keeps the GC away from them until the write below
    env.DB.prepare(
      `UPDATE blobs SET last_seen_at = ?1 WHERE deleting = 0 AND id IN (SELECT value FROM json_each(?2))
         AND (id IN (SELECT value FROM json_each(?3)) OR EXISTS (SELECT 1 FROM blob_owners o WHERE o.account_id = ?4 AND o.blob_id = blobs.id))`,
    ).bind(now, ids, sameIds, accountId),
    env.DB.prepare(
      `SELECT j.value AS id, b.deleting AS deleting,
              EXISTS (SELECT 1 FROM blob_owners o WHERE o.account_id = ?2 AND o.blob_id = j.value) AS owned
         FROM json_each(?1) j LEFT JOIN blobs b ON b.id = j.value`,
    ).bind(ids, accountId),
    storageStmt(env, accountId),
  ]);
  const state = new Map((rows!.results as { id: string; deleting: number | null; owned: number }[]).map((r) => [r.id, r]));

  // Storage quota: owned blobs are free, everything else must fit together, or nothing of the bundle is registered.
  const room = storageRoom(account!.results[0] as StorageRow | undefined);
  const added = sent.reduce((n, s) => n + (state.get(s.id)!.owned ? 0 : s.size), 0);
  if (room && added > 0 && room.used + added > room.limit) throw quotaExceeded("storage_bytes", room.limit, room.used);

  /** `known` = had a blobs row when read: such a row is never inserted again, so a GC that finished meanwhile wins. */
  const register: { id: string; size: number; known: number }[] = [];
  for (const s of sent) {
    const st = state.get(s.id)!;
    const known = st.deleting !== null;
    if (st.deleting === 1) continue;
    if (!st.owned) {
      // other bytes: not a claim; skipped: there is no object of ours
      if (s.object === "other" || s.object === "skipped") continue;
      // no row but an object that was already there: the GC removed both since it was compared
      if (s.object === "same" && !known && !(await env.BLOBS.head(blobKey(s.id)))) continue;
    }
    register.push({ id: s.id, size: s.size, known: known ? 1 : 0 });
  }

  const registered = new Set<string>();
  if (register.length > 0) {
    const list = JSON.stringify(register);
    const listed = "SELECT json_extract(value, '$.id') FROM json_each(?1)";
    // rows this account does not own yet, and may
    const newlyOwned = `b.id IN (${listed}) AND b.deleting = 0
       AND EXISTS (SELECT 1 FROM accounts WHERE id = ?2)
       AND NOT EXISTS (SELECT 1 FROM blob_owners o WHERE o.account_id = ?2 AND o.blob_id = b.id)`;
    const res = await env.DB.batch([
      env.DB.prepare(
        `INSERT INTO blobs (id, size, created_at, last_seen_at)
         SELECT json_extract(value, '$.id'), json_extract(value, '$.size'), ?2, ?2 FROM json_each(?1) WHERE json_extract(value, '$.known') = 0
         ON CONFLICT (id) DO UPDATE SET last_seen_at = excluded.last_seen_at WHERE blobs.deleting = 0`,
      ).bind(list, now),
      // the counter first: the sum of exactly the rows the next statement adds (one batch is one transaction)
      env.DB.prepare(
        `UPDATE accounts SET used_bytes = used_bytes + COALESCE((SELECT SUM(b.size) FROM blobs b WHERE ${newlyOwned}), 0) WHERE id = ?2`,
      ).bind(list, accountId),
      env.DB.prepare(`INSERT INTO blob_owners (account_id, blob_id) SELECT ?2, b.id FROM blobs b WHERE ${newlyOwned}`).bind(list, accountId),
      // the re-check, in the same transaction: not marked by the GC, and really owned
      env.DB.prepare(
        `SELECT b.id AS id FROM blobs b JOIN blob_owners o ON o.blob_id = b.id AND o.account_id = ?2
          WHERE b.deleting = 0 AND b.id IN (${listed})`,
      ).bind(list, accountId),
    ]);
    for (const r of res[3]!.results as { id: string }[]) registered.add(r.id);
  }
  return json({
    results: sent.map((s) => ({ id: s.id, status: !registered.has(s.id) ? "refused" : s.object === "created" ? "stored" : "existed" })),
  });
}
