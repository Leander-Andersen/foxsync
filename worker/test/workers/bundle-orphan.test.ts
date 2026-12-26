import { env } from "cloudflare:workers";
import { describe, expect, it, vi } from "vitest";
import { gcBlobs } from "../../src/gc";
import { ADMIN, baseEnv, call, enrollDevice, freshEmail, jsonOf, randHex, type Dev, type TestEnv } from "./helpers";

// Uploads that were interrupted, broken or overtaken by another one.

const DAY = 24 * 3600 * 1000;
const keyOf = (id: string) => `blobs/${id.slice(0, 2)}/${id}`;
const bytes = (n = 80) => crypto.getRandomValues(new Uint8Array(n));

function frames(list: [string, Uint8Array][]) {
  const out = new Uint8Array(list.reduce((n, [, d]) => n + 36 + d.byteLength, 0));
  let o = 0;
  for (const [id, data] of list) {
    out.set(id.match(/../g)!.map((x) => parseInt(x, 16)), o);
    new DataView(out.buffer).setUint32(o + 32, data.byteLength);
    out.set(data, o + 36);
    o += 36 + data.byteLength;
  }
  return out;
}

/** The env with `before(operation, sql)` awaited in front of every R2 and D1 operation. */
function hooked(before: (op: string, sql: string) => Promise<void> | void): TestEnv {
  const wrap = (op: string, f: (...a: any[]) => any, sql = "") => async (...a: any[]) => (await before(op, sql), f(...a));
  const BLOBS = Object.fromEntries((["put", "get", "head", "delete", "list"] as const).map((m) => [m, wrap(m, (env.BLOBS[m] as any).bind(env.BLOBS))]));
  const real = new WeakMap<object, D1PreparedStatement>();
  const stmt = (s: D1PreparedStatement, sql: string): any => {
    const w = {
      bind: (...a: unknown[]) => stmt(s.bind(...a), sql),
      first: wrap("first", () => s.first(), sql),
      run: wrap("run", () => s.run(), sql),
      all: wrap("all", () => s.all(), sql),
    };
    real.set(w, s);
    return w;
  };
  const DB = {
    prepare: (sql: string) => stmt(env.DB.prepare(sql), sql),
    batch: wrap("batch", (l: any[]) => env.DB.batch(l.map((w) => real.get(w)!))),
  };
  return new Proxy(baseEnv(), { get: (t, k) => (k === "BLOBS" ? BLOBS : k === "DB" ? DB : Reflect.get(t, k)) });
}

const single = (dev: Dev, id: string, d: Uint8Array<ArrayBuffer>, e?: TestEnv) => call(`/api/blobs/${id}`, { method: "PUT", token: dev.access, body: d }, e);
const bundle = (dev: Dev, b: Uint8Array<ArrayBuffer>, e?: TestEnv) => call("/api/blobs/put", { method: "POST", token: dev.access, body: b }, e);
const statuses = async (r: Response) => (await jsonOf(r)).results.map((x: any) => x.status);
const device = () => enrollDevice("d", freshEmail("orphan"));
const row = (id: string) =>
  env.DB.prepare("SELECT deleting, (SELECT COUNT(*) FROM blob_owners WHERE blob_id = ?1) AS owners FROM blobs WHERE id = ?1").bind(id).first<{ deleting: number; owners: number }>();
const stored = async (id: string) => new Uint8Array(await (await env.BLOBS.get(keyOf(id)))!.arrayBuffer());
/** A row without an owner, as an upload that ended between its reservation and its registration left it. */
async function abandoned(id: string) {
  await env.BLOBS.put(keyOf(id), bytes());
  await env.DB.prepare("INSERT INTO blobs (id, size, created_at, last_seen_at) VALUES (?1, 80, ?2, ?2)").bind(id, Date.now() - 1000).run();
}

describe("interrupted uploads", () => {
  it("a row nobody holds is replaced by the next upload, on both routes", async () => {
    const dev = await device();
    const [a, b] = [randHex(), randHex()];
    await abandoned(a);
    await abandoned(b);
    const [da, db] = [bytes(), bytes()];
    expect((await single(dev, a, da)).status).toBe(201);
    expect(await statuses(await bundle(dev, frames([[b, db]])))).toEqual(["stored"]);
    expect([await stored(a), await stored(b)]).toEqual([da, db]);
    expect([await row(a), await row(b)]).toEqual([{ deleting: 0, owners: 1 }, { deleting: 0, owners: 1 }]);
  });

  it("a row only a snapshot holds is not replaced", async () => {
    const dev = await device();
    const id = randHex();
    await abandoned(id);
    const before = await stored(id);
    await env.DB.prepare("INSERT INTO snapshot_blobs (snapshot_id, blob_id, dead) VALUES (?1, ?2, 0)").bind(randHex(), id).run();
    expect((await single(dev, id, bytes())).status).toBe(409);
    expect(await statuses(await bundle(dev, frames([[id, bytes()]])))).toEqual(["refused"]);
    expect(await stored(id)).toEqual(before);
    expect(await row(id)).toEqual({ deleting: 0, owners: 0 });
  });

  it("the single route gives its row back when R2 fails", async () => {
    const dev = await device();
    const id = randHex();
    const d = bytes();
    await env.BLOBS.put(keyOf(id), bytes());
    let puts = 0;
    const e = hooked((op) => {
      if (op === "put" && ++puts === 2) throw new Error("r2 down");
    });
    expect((await single(dev, id, d, e)).status).toBe(500);
    expect(await row(id)).toBeNull();
    expect((await single(dev, id, d)).status).toBe(201);
  });

  for (const sameAccount of [true, false]) {
    it(`a second upload while a bundle is under way (${sameAccount ? "same" : "other"} account)`, async () => {
      const first = await device();
      const second = sameAccount ? first : await device();
      const id = randHex();
      await env.BLOBS.put(keyOf(id), bytes());
      const [d1, d2] = [bytes(), bytes()];
      let n = 0;
      let other: number | undefined;
      // right before the first bundle reads the rows
      const e = hooked(async (op) => {
        if (op === "batch" && n++ === 1) other = (await single(second, id, d2)).status;
      });
      expect(await statuses(await bundle(first, frames([[id, d1]]), e))).toEqual(sameAccount ? ["stored"] : ["refused"]);
      expect(other).toBe(201);
      expect(await stored(id)).toEqual(d2);
      expect(await row(id)).toEqual({ deleting: 0, owners: 1 });
    });
  }

  it("a bundle that created the object does not register over another upload's row", async () => {
    const [first, second] = [await device(), await device()];
    const id = randHex();
    const d2 = bytes();
    let n = 0;
    const e = hooked(async (op) => {
      if (op === "batch" && n++ === 1) expect((await single(second, id, d2)).status).toBe(201);
    });
    expect(await statuses(await bundle(first, frames([[id, bytes()]]), e))).toEqual(["refused"]);
    expect(await stored(id)).toEqual(d2);
    expect(await row(id)).toEqual({ deleting: 0, owners: 1 });
  });

  it("the single route does not register over a row taken meanwhile", async () => {
    const [first, second] = [await device(), await device()];
    const id = randHex();
    const d2 = bytes();
    let done = false;
    const e = hooked(async (op) => {
      if (op === "batch" && !done) {
        done = true;
        expect((await single(second, id, d2)).status).toBe(201);
      }
    });
    expect((await single(first, id, bytes(), e)).status).toBe(409);
    expect(await stored(id)).toEqual(d2);
    expect(await row(id)).toEqual({ deleting: 0, owners: 1 });
  });

  // Both draws fall in the same millisecond of the minute: only their fractions differ.
  for (const route of ["single", "bundle"]) {
    it(`two uploads whose draws nearly agree are still told apart (${route})`, async () => {
      const [first, second] = [await device(), await device()];
      const id = randHex();
      const d2 = bytes();
      const now = Date.now();
      const clock = vi.spyOn(Date, "now").mockReturnValue(now);
      let draws = 0;
      const random = vi.spyOn(Math, "random").mockImplementation(() => 0.5 + ++draws * 1e-7);
      try {
        // right before the first upload's registration writes: the bundle's second batch once its object is there
        let batches = 0;
        const e = hooked(async (op) => {
          if (op !== "batch" || !(await env.BLOBS.head(keyOf(id)))) return;
          if (++batches === (route === "single" ? 1 : 2)) expect((await single(second, id, d2)).status).toBe(201);
        });
        if (route === "single") expect((await single(first, id, bytes(), e)).status).toBe(409);
        else expect(await statuses(await bundle(first, frames([[id, bytes()]]), e))).toEqual(["refused"]);
      } finally {
        clock.mockRestore();
        random.mockRestore();
      }
      expect(await stored(id)).toEqual(d2);
      expect(await row(id)).toEqual({ deleting: 0, owners: 1 });
    });
  }

  // The first upload has taken the row and has not written yet; the second takes it over and finishes. The first must
  // not replace what is now registered.
  for (const [route, row0] of [["single", "row"], ["single", "no row"], ["bundle", "row"], ["bundle", "no row"]]) {
    it(`an upload that was overtaken does not replace the registered object (${route}, ${row0} before)`, async () => {
      const [first, second] = [await device(), await device()];
      const id = randHex();
      if (row0 === "row") await abandoned(id);
      else await env.BLOBS.put(keyOf(id), bytes());
      const d2 = bytes();
      let taken = false;
      let done = false;
      const e = hooked(async (op, sql) => {
        if (taken && !done) {
          done = true;
          expect((await single(second, id, d2)).status).toBe(201);
        }
        // takeBlob: the next call of this upload is the first one with the row in place
        if (op === "run" && sql.startsWith("INSERT INTO blobs")) taken = true;
      });
      if (route === "single") expect((await single(first, id, bytes(), e)).status).toBe(409);
      else expect(await statuses(await bundle(first, frames([[id, bytes()]]), e))).toEqual(["refused"]);
      expect(done).toBe(true);
      expect(await stored(id)).toEqual(d2);
      expect(await row(id)).toEqual({ deleting: 0, owners: 1 });
    });
  }
});

describe("broken bundles", () => {
  async function account(limit: number) {
    const email = freshEmail("broken");
    const dev = await enrollDevice("d", email);
    const acc = (await jsonOf(await call("/app/api/session", { as: email }))).account.id as string;
    // tiny limits go straight to the table: the admin route refuses them
    await env.DB.prepare("UPDATE accounts SET quota_bytes = ?1 WHERE id = ?2").bind(limit, acc).run();
    const used = async () => (await env.DB.prepare("SELECT used_bytes AS n FROM accounts WHERE id = ?1").bind(acc).first<{ n: number }>())!.n;
    return { dev, used };
  }

  it("count against the quota, request after request", async () => {
    const { dev, used } = await account(1000);
    const ids: string[] = [];
    const statusesSeen: number[] = [];
    for (let i = 0; i < 4; i++) {
      const list = Array.from({ length: 4 }, () => [randHex(), bytes(100)] as [string, Uint8Array]);
      ids.push(...list.map((x) => x[0]));
      const good = frames(list);
      const broken = new Uint8Array(good.byteLength + 1);
      broken.set(good);
      statusesSeen.push((await bundle(dev, broken)).status);
    }
    expect(statusesSeen).toEqual([400, 400, 400, 400]);
    expect(await used()).toBe(1000);
    let objects = 0;
    for (const id of ids) if (await env.BLOBS.head(keyOf(id))) objects++;
    expect(objects).toBe(10);
  });

  it("does not register a blob whose object the GC has just removed", async () => {
    const dev = await device();
    const id = randHex();
    // an earlier GC stopped after its R2 delete and before the row delete
    await env.DB.prepare("INSERT INTO blobs (id, size, created_at, last_seen_at, deleting) VALUES (?1, 80, 1, 1, 1)").bind(id).run();
    let n = 0;
    const e = hooked(async (op) => {
      if (op === "batch" && n++ === 1) await gcBlobs(env as any, Date.now() + DAY);
    });
    expect(await statuses(await bundle(dev, frames([[id, bytes()]]), e))).toEqual(["refused"]);
    expect(await env.BLOBS.head(keyOf(id))).toBeNull();
    expect(await row(id)).toBeNull();
    expect(await statuses(await bundle(dev, frames([[id, bytes()]])))).toEqual(["stored"]);
  });
});
