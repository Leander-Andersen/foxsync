// DESIGN section 95: a big account is finished in a few runs, and one run keeps to its time and its lease.
import { env } from "cloudflare:workers";
import { expect, it } from "vitest";
import { advanceDeletion, runDeletions } from "../../src/accountDelete";
import { enrollDevice, ensureAccount, freshEmail } from "./helpers";
import { begin, count, due, run, state } from "./account-delete-util";

function counting(r2Delay = 0) {
  const n = { d1: 0, r2: 0, do: 0, maxKeys: 0 };
  const wrap = (s: D1PreparedStatement): any => ({ s, bind: (...v: unknown[]) => { if (v.length > 100) throw new Error("params"); for (const x of v) if (typeof x === "string" && x.length > 2_000_000) throw new Error("too big"); return wrap(s.bind(...v)); }, first: () => (n.d1++, s.first()), all: () => (n.d1++, s.all()), run: () => (n.d1++, s.run()) });
  const DB = { prepare: (q: string) => wrap(env.DB.prepare(q)), batch: (l: any[]) => (n.d1++, env.DB.batch(l.map((x) => x.s))) };
  const BLOBS = { delete: async (k: string[]) => { n.r2++; n.maxKeys = Math.max(n.maxKeys, k.length); if (k.length > 1000) throw new Error("keys"); if (r2Delay) await new Promise((r) => setTimeout(r, r2Delay)); } };
  const PROFILE_DO = { jurisdiction: () => { throw new Error("not locally"); }, idFromName: (x: string) => env.PROFILE_DO.idFromName(x), get: (i: DurableObjectId) => { const s = env.PROFILE_DO.get(i); return { purge: () => (n.do++, s.purge()), forget: () => (n.do++, s.forget()) }; } };
  return { n, env: new Proxy(env, { get: (t, k) => (k === "DB" ? DB : k === "BLOBS" ? BLOBS : k === "PROFILE_DO" ? PROFILE_DO : Reflect.get(t, k)) }) as unknown as Env };
}

async function big(profiles: number, versions: number, files: number, createdAt: number) {
  const email = freshEmail("big");
  const dev = await enrollDevice("pc", email);
  const acc = await ensureAccount(email);
  const tag = acc.slice(-8);
  const seq = (n: number) => `WITH RECURSIVE s(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM s WHERE i < ${n - 1})`;
  const hex = (e: string) => `(printf('%016x', ${e}) || '${acc.toLowerCase().replace(/[^0-9a-f]/g, "0").padEnd(48, "0").slice(0, 48)}')`;
  const pid = (e: string) => `('01BG${tag}' || printf('%014d', ${e}))`;
  const sid = (e: string) => `('01BS${tag}' || printf('%014d', ${e}))`;
  await run(`${seq(profiles)} INSERT INTO profiles (id, name, account_id, created_at) SELECT ${pid("i")}, 'p' || i, '${acc}', 1 FROM s`);
  await run(`${seq(versions)} INSERT INTO snapshots (id, profile_id, layer, device_id, manifest_blob, size, created_at) SELECT ${sid("i")}, ${pid(`i % ${profiles}`)}, 'common', '${dev.deviceId}', ${hex("i")}, 1, 1 FROM s`);
  await run(`${seq(files)} INSERT INTO blobs (id, size, created_at, last_seen_at) SELECT ${hex("i")}, 100, ${createdAt}, ${createdAt} FROM s`);
  await run(`${seq(files)} INSERT INTO blob_owners (account_id, blob_id) SELECT '${acc}', ${hex("i")} FROM s`);
  await run(`${seq(files - versions)} INSERT INTO snapshot_blobs (snapshot_id, blob_id, dead) SELECT ${sid(`i % ${versions}`)}, ${hex(`i + ${versions}`)}, 0 FROM s`);
  return { acc, email };
}

for (const [name, profiles, createdAt] of [["old files, 50 profiles", 50, 1], ["files of today, 50 profiles", 50, Date.now()], ["old files, one profile with all versions", 1, 1]] as const)
  it(`${name}`, { timeout: 600_000 }, async () => {
    const { acc, email } = await big(profiles, 20_000, 200_000, createdAt);
    const id = await begin(acc, email);
      for (let i = 0; i < 60 && (await state(id)).state !== "done"; i++) {
      const c = counting();
      await runDeletions(c.env, Date.now() + 60_000);
      const s = await state(id);
      if (s.step === "sweep") await due(id);
    }
    expect((await state(id)).state).toBe("done");
    expect(await count("SELECT (SELECT COUNT(*) FROM blob_owners WHERE account_id = ?1) + (SELECT COUNT(*) FROM snapshots WHERE id LIKE '01BS%') + (SELECT COUNT(*) FROM snapshot_blobs WHERE snapshot_id LIKE '01BS%') + (SELECT COUNT(*) FROM blobs WHERE size = 100) AS n", acc)).toBe(0);
  });

it("a run stops near its time (R2 needs 100 ms for 500 files)", { timeout: 300_000 }, async () => {
  const { acc, email } = await big(1, 5000, 50_000, 1);
  const id = await begin(acc, email);
  const c = counting(100);
  const t = Date.now();
  await advanceDeletion(c.env, id, t + 1000, { steps: 40 });
  const ms = Date.now() - t;
  expect(ms).toBeLessThan(2000);
});

/** An env whose D1 batches take `ms`, and that calls `on` before each. */
function slow(ms: number, on: () => Promise<void> = async () => {}) {
  const DB = { prepare: (q: string) => env.DB.prepare(q), batch: async (l: D1PreparedStatement[]) => (await on(), await new Promise((r) => setTimeout(r, ms)), env.DB.batch(l)) };
  return new Proxy(env, { get: (t, k) => (k === "DB" ? DB : Reflect.get(t, k)) }) as unknown as Env;
}
const versions = () => count("SELECT COUNT(*) AS n FROM snapshots WHERE id LIKE '01BS%'");

it("the time is looked at between the slices of one profile", { timeout: 120_000 }, async () => {
  await run("DELETE FROM snapshots WHERE id LIKE '01BS%'");
  const { acc, email } = await big(1, 100, 100, 1);
  const id = await begin(acc, email);
  const t = Date.now();
  await advanceDeletion(slow(100), id, t + 500, { steps: 1000, chunk: 1 });
  expect(Date.now() - t).toBeLessThan(2000);
  expect(await versions()).toBeGreaterThan(50);
  expect((await state(id)).state).toBe("running");
  await advanceDeletion(env as any, id, Date.now() + 60_000);
});

it("a runner whose lease went to another writes nothing more", { timeout: 120_000 }, async () => {
  await run("DELETE FROM snapshots WHERE id LIKE '01BS%'");
  const { acc, email } = await big(1, 20, 20, 1);
  const id = await begin(acc, email);
  // after some slices somebody else holds the job
  let batches = 0;
  const theirs = Date.now() + 3600_000;
  await advanceDeletion(
    slow(0, async () => {
      if (++batches === 6) await run("UPDATE account_deletions SET lease_until = ?2 WHERE id = ?1", id, theirs);
    }),
    id,
    Date.now() + 60_000,
    { steps: 1000, chunk: 1 },
  );
  expect(await versions()).toBeGreaterThan(10);
  expect(await state(id)).toMatchObject({ lease_until: theirs, state: "running", step: "profiles", error_code: null });
});
