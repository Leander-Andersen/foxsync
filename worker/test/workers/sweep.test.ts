import { env } from "cloudflare:workers";
import { beforeAll, describe, expect, it } from "vitest";
import { gcBlobs, sweepOrphans } from "../../src/gc";
import { baseEnv, call, enrollDevice, freshEmail, jsonOf, randHex, type Dev, type TestEnv } from "./helpers";

const DAY = 24 * 3600 * 1000;
/** R2 upload times cannot be set, so the sweep is run "two days from now". */
const later = () => Date.now() + 2 * DAY;
const keyOf = (id: string) => `blobs/${id.slice(0, 2)}/${id}`;
const exists = async (key: string) => (await env.BLOBS.head(key)) !== null;
const rowOf = (id: string) => env.DB.prepare("SELECT size, deleting FROM blobs WHERE id = ?1").bind(id).first<{ size: number; deleting: number }>();
const bytes = () => crypto.getRandomValues(new Uint8Array(80));
const sweep = (e: TestEnv = baseEnv(), opts = {}) => sweepOrphans(e as any, later(), opts);

function frames(id: string, data: Uint8Array) {
  const out = new Uint8Array(36 + data.byteLength);
  out.set(id.match(/../g)!.map((x) => parseInt(x, 16)));
  new DataView(out.buffer).setUint32(32, data.byteLength);
  out.set(data, 36);
  return out;
}

/** The env with `before(operation)` awaited in front of every R2 and D1 operation. */
function hooked(before: (op: string) => Promise<void> | void): TestEnv {
  const wrap = <T extends (...a: any[]) => any>(op: string, f: T) => (async (...a: Parameters<T>) => (await before(op), f(...a))) as unknown as T;
  const BLOBS = Object.fromEntries((["put", "get", "head", "delete", "list"] as const).map((m) => [m, wrap(m, (env.BLOBS[m] as any).bind(env.BLOBS))]));
  const real = new WeakMap<object, D1PreparedStatement>();
  const stmt = (s: D1PreparedStatement): any => {
    const w = {
      bind: (...a: unknown[]) => stmt(s.bind(...a)),
      first: wrap("first", () => s.first()),
      run: wrap("run", () => s.run()),
      all: wrap("all", () => s.all()),
    };
    real.set(w, s);
    return w;
  };
  const DB = {
    prepare: (sql: string) => stmt(env.DB.prepare(sql)),
    batch: wrap("batch", (list: D1PreparedStatement[]) => env.DB.batch(list.map((w) => real.get(w)!))),
  };
  return new Proxy(baseEnv(), { get: (t, k) => (k === "BLOBS" ? BLOBS : k === "DB" ? DB : Reflect.get(t, k)) });
}

type Outcome = "ok" | "busy";
async function upload(route: "single" | "bundle", dev: Dev, id: string, data: Uint8Array<ArrayBuffer>, e: TestEnv = baseEnv()): Promise<Outcome> {
  if (route === "single") {
    const r = await call(`/api/blobs/${id}`, { method: "PUT", token: dev.access, body: data }, e);
    if (r.status === 503) return "busy";
    expect([200, 201], await r.clone().text()).toContain(r.status);
    return "ok";
  }
  const r = await call("/api/blobs/put", { method: "POST", token: dev.access, body: frames(id, data) }, e);
  expect(r.status).toBe(200);
  const status = (await jsonOf(r)).results[0].status;
  return status === "refused" ? "busy" : "ok";
}

/** Owned means the object is there with these bytes. */
async function check(dev: Dev, id: string, data: Uint8Array, outcome: Outcome, where: string) {
  const g = await call(`/api/blobs/${id}`, { token: dev.access });
  const owned = (await env.DB.prepare("SELECT COUNT(*) AS n FROM blob_owners WHERE blob_id = ?1").bind(id).first<{ n: number }>())!.n > 0;
  if (outcome === "ok") expect([owned, g.status], where).toEqual([true, 200]);
  if (owned) expect(new Uint8Array(await g.arrayBuffer()), where).toEqual(data);
  else await g.body?.cancel();
}

/** Runs `f` until it is about to do its operation number `stop`, and holds it there until release(). */
function paused<T>(stop: number, f: (e: TestEnv) => Promise<T>) {
  let n = 0;
  let release!: () => void;
  let reached!: () => void;
  const gate = new Promise<void>((r) => (release = r));
  const there = new Promise<void>((r) => (reached = r));
  const done = f(
    hooked(async () => {
      if (n++ === stop) {
        reached();
        await gate;
      }
    }),
  );
  return { held: Promise.race([there.then(() => true), done.then(() => false)]), release, done };
}

let dev: Dev;
beforeAll(async () => {
  dev = await enrollDevice("d", freshEmail("sweep"));
});

describe("orphan sweep", () => {
  it("removes an old orphan; keeps a fresh one and registered blobs; counters unchanged", async () => {
    const [orphan, owned, unowned] = [randHex(), randHex(), randHex()];
    await upload("single", dev, owned, bytes());
    await upload("single", dev, unowned, bytes());
    await env.DB.prepare("DELETE FROM blob_owners WHERE blob_id = ?1").bind(unowned).run();
    await env.BLOBS.put(keyOf(orphan), bytes());
    const used = () => env.DB.prepare("SELECT SUM(used_bytes) AS n FROM accounts").first<{ n: number }>();
    const before = await used();
    expect(await sweepOrphans(env as any, Date.now())).toBe(0);
    expect(await exists(keyOf(orphan))).toBe(true);
    expect(await sweep()).toBe(1);
    expect([await exists(keyOf(orphan)), await exists(keyOf(owned)), await exists(keyOf(unowned))]).toEqual([false, true, true]);
    expect(await rowOf(orphan)).toBeNull();
    expect(await used()).toEqual(before);
  });

  it("lists and touches only the blob prefix", async () => {
    const id = randHex();
    const others = [`agent/${id}`, `releases/${id}`, "agent/manifest.json", `blobs-old/${id}`, `zz/${id}`, "blobs/notes.txt"];
    for (const k of others) await env.BLOBS.put(k, "x");
    const prefixes: unknown[] = [];
    const list = env.BLOBS.list.bind(env.BLOBS);
    const BLOBS = { list: (o: R2ListOptions) => (prefixes.push(o.prefix), list(o)), head: env.BLOBS.head.bind(env.BLOBS), delete: env.BLOBS.delete.bind(env.BLOBS) };
    await sweep(new Proxy(baseEnv(), { get: (t, k) => (k === "BLOBS" ? BLOBS : Reflect.get(t, k)) }), { pageSize: 2 });
    expect(new Set(prefixes)).toEqual(new Set(["blobs/"]));
    for (const k of others) expect(await exists(k), k).toBe(true);
    await env.BLOBS.delete(others);
  });

  it("works through the bucket over several runs and starts over", async () => {
    await env.DB.prepare("DELETE FROM gc_state WHERE name = 'orphan_sweep_at'").run();
    const listed = async () => (await env.BLOBS.list({ prefix: "blobs/" })).objects.length;
    const place = async () => (await env.DB.prepare("SELECT value FROM gc_state WHERE name = 'orphan_sweep_at'").first<{ value: number }>())!.value;
    const kept = await listed();
    const ids = Array.from({ length: 9 }, () => randHex());
    for (const id of ids) await env.BLOBS.put(keyOf(id), "x");
    let removed = 0;
    let runs = 0;
    do {
      removed += await sweep(baseEnv(), { pageSize: 2, maxPages: 2 });
      expect(++runs).toBeLessThan(20);
    } while ((await place()) !== 0);
    expect(runs).toBeGreaterThan(1);
    expect([removed, await listed()]).toEqual([9, kept]);
  });

  it("finishes a mark an earlier run left, and gcBlobs leaves it to the sweep", async () => {
    const [there, gone] = [randHex(), randHex()];
    await env.BLOBS.put(keyOf(there), bytes());
    for (const id of [there, gone]) await env.DB.prepare("INSERT INTO blobs (id, size, created_at, last_seen_at, deleting) VALUES (?1, 0, 0, 0, 1)").bind(id).run();
    await gcBlobs(env as any, Date.now());
    expect(await rowOf(there)).not.toBeNull();
    expect(await upload("single", dev, there, bytes())).toBe("busy");
    expect(await sweep()).toBe(1);
    expect([await rowOf(there), await rowOf(gone), await exists(keyOf(there))]).toEqual([null, null, false]);
  });

  for (const route of ["single", "bundle"] as const) {
    for (const same of [false, true]) {
      it(`${route} upload of an orphan's id (${same ? "same" : "other"} bytes) interleaved with the sweep at every step`, async () => {
        await sweep(); // nothing else to find
        let schedules = 0;
        for (let i = 0, more = true; more; i++) {
          for (let j = 0, going = true; going; j++) {
            const id = randHex();
            const data = bytes();
            await env.BLOBS.put(keyOf(id), same ? data : bytes());
            await env.DB.prepare("DELETE FROM gc_state WHERE name = 'orphan_sweep_at'").run();
            const up = paused(i, (e) => upload(route, dev, id, data, e));
            more = await up.held;
            const gc = paused(j, (e) => sweep(e));
            going = await gc.held;
            up.release();
            const outcome = await up.done;
            await check(dev, id, data, outcome, `upload at ${i}, sweep at ${j}`);
            gc.release();
            await gc.done;
            await check(dev, id, data, outcome, `upload at ${i}, sweep at ${j}, after`);
            if (outcome === "busy") {
              expect(await upload(route, dev, id, data)).toBe("ok");
              await check(dev, id, data, "ok", `resend ${i} ${j}`);
            }
            await env.DB.prepare("DELETE FROM blob_owners WHERE blob_id = ?1").bind(id).run();
            schedules++;
          }
        }
        expect(schedules).toBeGreaterThan(20);
      }, 60_000);
    }
  }
});

describe("bundle routes under failure", () => {
  it("get: R2 failing in the middle errors the stream after whole frames only", async () => {
    const blobs = Array.from({ length: 4 }, () => ({ id: randHex(), data: bytes() }));
    for (const b of blobs) await upload("single", dev, b.id, b.data);
    const get = env.BLOBS.get.bind(env.BLOBS);
    const BLOBS = { get: (k: string) => (k === keyOf(blobs[2]!.id) ? Promise.reject(new Error("r2 down")) : get(k)) };
    const e = new Proxy(baseEnv(), { get: (t, k) => (k === "BLOBS" ? BLOBS : Reflect.get(t, k)) });
    const r = await call("/api/blobs/get", { method: "POST", token: dev.access, json: { ids: blobs.map((b) => b.id) } }, e);
    expect(r.status).toBe(200);
    const reader = r.body!.getReader();
    let got = 0;
    const read = async () => {
      for (;;) {
        const { done, value } = await reader.read();
        if (done) return;
        got += value!.byteLength;
      }
    };
    await expect(read()).rejects.toThrow("r2 down");
    expect(got).toBe(2 * (36 + 80));
  });

  // the GC runs right before the bundle's n-th D1 batch: before it reads the rows, and between that and registering
  // (D1 batch 0 is the one before the body is read)
  for (const batch of [1, 2]) {
    it(`put: the GC removing a blob before D1 batch ${batch} refuses it, and a resend stores it`, async () => {
      const id = randHex();
      const data = bytes();
      await upload("single", dev, id, data);
      await env.DB.prepare("DELETE FROM blob_owners WHERE blob_id = ?1").bind(id).run();
      await env.DB.prepare("UPDATE blobs SET created_at = 0, last_seen_at = 0 WHERE id = ?1").bind(id).run();
      let n = 0;
      let collected = 0;
      const e = hooked(async (op) => {
        // two days on: also past the touch of the bundle's first batch
        if (op === "batch" && n++ === batch) collected = await gcBlobs(env as any, later());
      });
      expect(await upload("bundle", dev, id, data, e)).toBe("busy");
      expect(collected).toBeGreaterThan(0);
      await check(dev, id, data, "busy", "after gc");
      expect(await upload("bundle", dev, id, data)).toBe("ok");
      await check(dev, id, data, "ok", "resend");
    });
  }
});
