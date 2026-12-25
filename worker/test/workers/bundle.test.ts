import { env } from "cloudflare:workers";
import { describe, expect, it } from "vitest";
import { gcBlobs } from "../../src/gc";
import { ADMIN, call, enrollDevice, freshEmail, jsonOf, putBlob, randHex, type Dev } from "./helpers";

const MB = 1024 * 1024;
const bytes = (n: number) => {
  const out = new Uint8Array(n);
  for (let off = 0; off < n; off += 65536) crypto.getRandomValues(out.subarray(off, off + 65536));
  return out;
};
const keyOf = (id: string) => `blobs/${id.slice(0, 2)}/${id}`;
type Blob_ = { id: string; data: Uint8Array<ArrayBuffer> };
const blob = (n = 64): Blob_ => ({ id: randHex(), data: bytes(n) });

function concat(parts: Uint8Array[]) {
  const out = new Uint8Array(parts.reduce((n, p) => n + p.byteLength, 0));
  let off = 0;
  for (const p of parts) {
    out.set(p, off);
    off += p.byteLength;
  }
  return out;
}
function header(id: string, length: number): Uint8Array {
  const h = new Uint8Array(36);
  h.set(id.match(/../g)!.map((x) => parseInt(x, 16)));
  new DataView(h.buffer).setUint32(32, length);
  return h;
}
/** Compared instead of the bytes: toEqual over megabytes runs the test runtime out of memory. */
const sum = async (d: Uint8Array) => [...new Uint8Array(await crypto.subtle.digest("SHA-256", d))].map((b) => b.toString(16).padStart(2, "0")).join("");
const sums = (blobs: Blob_[]) => Promise.all(blobs.map(async (b) => ({ id: b.id, data: await sum(b.data) })));
const bundle = (blobs: Blob_[]) => concat(blobs.flatMap((b) => [header(b.id, b.data.byteLength), b.data]));

const put = (dev: Dev, body: BodyInit) => call("/api/blobs/put", { method: "POST", token: dev.access, body });
async function statuses(dev: Dev, blobs: Blob_[]): Promise<string[]> {
  const r = await put(dev, bundle(blobs));
  expect(r.status).toBe(200);
  const { results } = await jsonOf(r);
  expect(results.map((x: any) => x.id)).toEqual(blobs.map((b) => b.id));
  return results.map((x: any) => x.status);
}
async function get(dev: Dev, ids: string[]): Promise<{ id: string; data: string | null }[]> {
  const r = await call("/api/blobs/get", { method: "POST", token: dev.access, json: { ids } });
  expect(r.status).toBe(200);
  expect(r.headers.get("content-type")).toBe("application/octet-stream");
  const raw = new Uint8Array(await r.arrayBuffer());
  const out: { id: string; data: string | null }[] = [];
  for (let off = 0; off < raw.byteLength; ) {
    const id = [...raw.subarray(off, off + 32)].map((b) => b.toString(16).padStart(2, "0")).join("");
    const len = new DataView(raw.buffer, off + 32, 4).getUint32(0);
    off += 36;
    out.push({ id, data: len === 0xffffffff ? null : await sum(raw.subarray(off, off + len)) });
    if (len !== 0xffffffff) off += len;
  }
  return out;
}

async function account(limit: number | null = null): Promise<{ dev: Dev; acc: string }> {
  const email = freshEmail("bundle");
  const dev = await enrollDevice("d", email);
  const acc = (await jsonOf(await call("/app/api/session", { as: email }))).account.id as string;
  // tiny limits go straight to the table: the admin route refuses them
  if (limit !== null) await env.DB.prepare("UPDATE accounts SET quota_bytes = ?1 WHERE id = ?2").bind(limit, acc).run();
  return { dev, acc };
}
const used = async (acc: string) => (await env.DB.prepare("SELECT used_bytes AS n FROM accounts WHERE id = ?1").bind(acc).first<{ n: number }>())!.n;
const owns = async (acc: string) => (await env.DB.prepare("SELECT COUNT(*) AS n FROM blob_owners WHERE account_id = ?1").bind(acc).first<{ n: number }>())!.n;
const rowOf = (id: string) => env.DB.prepare("SELECT size, deleting FROM blobs WHERE id = ?1").bind(id).first<{ size: number; deleting: number }>();
const stored = async (id: string) => sum(new Uint8Array(await (await env.BLOBS.get(keyOf(id)))!.arrayBuffer()));

describe("blob bundles", () => {
  it("needs a device token", async () => {
    expect((await call("/api/blobs/put", { method: "POST", body: bundle([blob()]) })).status).toBe(401);
    expect((await call("/api/blobs/get", { method: "POST", json: { ids: [randHex()] } })).status).toBe(401);
  });

  it("round trip in request order, readable by the single route too", async () => {
    const { dev, acc } = await account();
    const blobs = [blob(1), blob(300_000), blob(77)];
    expect(await statuses(dev, blobs)).toEqual(["stored", "stored", "stored"]);
    expect(await used(acc)).toBe(300_078);
    const order = [blobs[2]!, blobs[0]!, blobs[1]!];
    expect(await get(dev, order.map((b) => b.id))).toEqual(await sums(order));
    const one = await call(`/api/blobs/${blobs[1]!.id}`, { token: dev.access });
    expect(await sum(new Uint8Array(await one.arrayBuffer()))).toBe(await sum(blobs[1]!.data));
  });

  it("get: missing, foreign and lost objects look the same", async () => {
    const mine = await account();
    const other = await account();
    const [a, lost, theirs] = [blob(), blob(), blob()];
    await statuses(mine.dev, [a, lost]);
    await statuses(other.dev, [theirs]);
    await env.BLOBS.delete(keyOf(lost.id));
    const unknown = randHex();
    expect(await get(mine.dev, [theirs.id, a.id, unknown, lost.id])).toEqual([
      { id: theirs.id, data: null },
      ...(await sums([a])),
      { id: unknown, data: null },
      { id: lost.id, data: null },
    ]);
  });

  it("get: refuses bad id lists", async () => {
    const { dev } = await account();
    const id = randHex();
    for (const ids of [[], ["zz"], [id, id], Array.from({ length: 65 }, () => randHex()), "x", [1]]) {
      const r = await call("/api/blobs/get", { method: "POST", token: dev.access, json: { ids } });
      expect([r.status, (await jsonOf(r)).error], JSON.stringify(ids).slice(0, 80)).toEqual([400, "invalid_ids"]);
    }
  });

  it("another account claims only with the identical bytes, and nothing is overwritten", async () => {
    const mine = await account();
    const other = await account();
    const [a, b] = [blob(100), blob(100)];
    await statuses(mine.dev, [a, b]);
    const fresh = blob(10);
    expect(await statuses(other.dev, [{ id: a.id, data: bytes(100) }, fresh, { id: b.id, data: b.data }])).toEqual(["refused", "stored", "existed"]);
    expect(await stored(a.id)).toBe(await sum(a.data));
    expect((await get(other.dev, [a.id]))[0]!.data).toBeNull();
    expect(await get(other.dev, [b.id])).toEqual(await sums([b]));
    expect(await used(other.acc)).toBe(110);
    // the owner may send other bytes again: kept as they were, counted once
    expect(await statuses(mine.dev, [{ id: a.id, data: bytes(120) }, b])).toEqual(["existed", "existed"]);
    expect(await stored(a.id)).toBe(await sum(a.data));
    expect(await used(mine.acc)).toBe(200);
  });

  it("replaces an object that has no row", async () => {
    const { dev } = await account();
    const [a, b] = [blob(50), blob(50)];
    await env.BLOBS.put(keyOf(a.id), bytes(50));
    await env.BLOBS.put(keyOf(b.id), b.data);
    expect(await statuses(dev, [a, b])).toEqual(["stored", "stored"]);
    expect(await stored(a.id)).toBe(await sum(a.data));
  });

  it("refuses a blob the GC is deleting, and stores the others", async () => {
    const { dev, acc } = await account();
    const [a, b, c] = [blob(40), blob(40), blob(40)];
    await statuses(dev, [a]);
    await env.DB.prepare("UPDATE blobs SET deleting = 1 WHERE id = ?1").bind(a.id).run();
    await env.DB.prepare("DELETE FROM blob_owners WHERE blob_id = ?1").bind(a.id).run();
    expect(await statuses(dev, [a, b])).toEqual(["refused", "stored"]);
    expect((await get(dev, [a.id]))[0]!.data).toBeNull();
    // also with the object already gone, between the GC's steps
    await env.BLOBS.delete(keyOf(a.id));
    expect(await statuses(dev, [a, c])).toEqual(["refused", "stored"]);
    expect(await used(acc)).toBe(120); // a was counted before it was marked; reconcile corrects that
    expect(await gcBlobs(env as any, Date.now())).toBeGreaterThan(0);
    expect(await statuses(dev, [a])).toEqual(["stored"]);
  });

  it("quota: owned blobs are free, the rest must fit together, a refusal keeps what was written", async () => {
    const { dev, acc } = await account(1000);
    const have = blob(600);
    await statuses(dev, [have]);
    const [a, b] = [blob(300), blob(300)];
    const r = await put(dev, bundle([have, a, b]));
    expect(r.status).toBe(429);
    expect(await jsonOf(r)).toEqual({ error: "quota_exceeded", quota: "storage_bytes", limit: 1000, used: 600 });
    // only what fits was written to R2, and that is counted
    expect([await owns(acc), await used(acc), await rowOf(b.id)]).toEqual([2, 900, null]);
    expect(await env.BLOBS.head(keyOf(b.id))).toBeNull();
    expect(await statuses(dev, [have, a])).toEqual(["existed", "existed"]);
    expect(await used(acc)).toBe(900);
    // full: a re-send of owned blobs still works
    const c = blob(100);
    await statuses(dev, [c]);
    expect(await statuses(dev, [have, c])).toEqual(["existed", "existed"]);
    expect(await used(acc)).toBe(1000);
  });

  it("quota also counts a claim of another account's blob", async () => {
    const mine = await account();
    const full = await account(50);
    const a = blob(100);
    await statuses(mine.dev, [a]);
    expect((await put(full.dev, bundle([a]))).status).toBe(429);
    expect(await owns(full.acc)).toBe(0);
  });

  it("counts exactly once across concurrent bundles with the same blobs and re-sends", async () => {
    const { dev, acc } = await account();
    const [shared, x, y] = [blob(1000), blob(10), blob(1)];
    const res = await Promise.all([statuses(dev, [shared, x]), statuses(dev, [y, shared]), statuses(dev, [shared, x, y])]);
    // a bundle that another one got in between of is refused for that blob: the agent then uses the single route
    for (const s of res.flat()) expect(["stored", "existed", "refused"]).toContain(s);
    expect(await used(acc)).toBe(1011);
    await statuses(dev, [shared, x, y, blob(5)]);
    await putBlob(dev, shared.data, shared.id);
    expect(await used(acc)).toBe(1016);
    expect(await owns(acc)).toBe(4);
  });

  it("malformed bundles of each kind: what was written is counted, and the GC removes it", async () => {
    const { dev, acc } = await account();
    const a = blob(20);
    const good = bundle([a]);
    const b = blob(20);
    const cases: Record<string, Uint8Array> = {
      empty: new Uint8Array(0),
      "cut header": concat([good, bundle([b]).slice(0, 35)]),
      "cut body": concat([good, bundle([b]).slice(0, -1)]),
      "trailing byte": concat([good, new Uint8Array(1)]),
      "zero length": concat([good, header(b.id, 0)]),
      "too long": concat([good, header(b.id, 10 * MB + 1), bytes(8)]),
      "missing marker": concat([good, header(b.id, 0xffffffff)]),
      duplicate: bundle([a, b, a]),
      "65 blobs": bundle(Array.from({ length: 65 }, () => blob(1))),
    };
    for (const [name, body] of Object.entries(cases)) {
      const r = await put(dev, body);
      expect([r.status, (await jsonOf(r)).error], name).toEqual([400, "invalid_bundle"]);
    }
    // a, the b of "duplicate" and the 64 whole frames of "65 blobs"
    expect([await owns(acc), await used(acc)]).toEqual([66, 104]);
    expect(await statuses(dev, [{ id: a.id, data: bytes(20) }])).toEqual(["existed"]);
    await gcBlobs(env as any, Date.now() + 2 * 24 * 3600 * 1000);
    expect([await owns(acc), await rowOf(a.id), await env.BLOBS.head(keyOf(a.id))]).toEqual([0, null, null]);
  });

  it("takes 64 blobs", async () => {
    const { dev, acc } = await account();
    const blobs = Array.from({ length: 64 }, (_, i) => blob(1000 + i));
    expect(await statuses(dev, blobs)).toEqual(Array(64).fill("stored"));
    expect(await used(acc)).toBe(64 * 1000 + 2016);
    expect(await get(dev, blobs.map((b) => b.id))).toEqual(await sums(blobs));
  });

  it("takes a blob of the maximum size, and limits the body", async () => {
    const { dev } = await account();
    const big = blob(10 * MB);
    expect(await statuses(dev, [big, blob(5)])).toEqual(["stored", "stored"]);
    expect(await get(dev, [big.id])).toEqual(await sums([big]));
    const r = await put(dev, bundle([blob(10 * MB), blob(6 * MB)]));
    expect([r.status, (await jsonOf(r)).error]).toEqual([413, "payload_too_large"]);
  });

  it("reads frames whatever the chunk boundaries are", async () => {
    const { dev } = await account();
    const blobs = [blob(100), blob(3), blob(200)];
    const raw = bundle(blobs);
    for (const size of [1, 7, 35, 37, 137]) {
      let off = 0;
      const stream = new ReadableStream<Uint8Array>({
        pull(c) {
          if (off >= raw.byteLength) return c.close();
          c.enqueue(raw.slice(off, (off += size)));
        },
      });
      const r = await put(dev, stream);
      expect(r.status, String(size)).toBe(200);
      expect((await jsonOf(r)).results.map((x: any) => x.id)).toEqual(blobs.map((b) => b.id));
    }
    expect(await get(dev, blobs.map((b) => b.id))).toEqual(await sums(blobs));
  });
});
