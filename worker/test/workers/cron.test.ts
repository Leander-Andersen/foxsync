// The daily jobs: accounts take turns over successive runs, and one failure does not stop the rest.
import { env } from "cloudflare:workers";
import { beforeAll, describe, expect, it } from "vitest";
import { pruneSnapshots, runCron } from "../../src/gc";
import { baseEnv, call, enrollDevice, ensureAccount, freshEmail, jsonOf, newProfile, putBlob, type TestEnv } from "./helpers";

const q = (sql: string, ...v: unknown[]) => env.DB.prepare(sql).bind(...v);

/** An account with three versions of one profile and the rule "keep the last one". */
async function account() {
  const email = freshEmail("cron");
  const dev = await enrollDevice("d", email);
  const acc = await ensureAccount(email);
  const pid = await newProfile(dev);
  let base: string | null = null;
  for (let i = 0; i < 3; i++) {
    const manifest = await putBlob(dev);
    const r = await call(`/api/profiles/${pid}/layers/common/commits`, { method: "POST", token: dev.access, json: { base, manifest_blob: manifest, size: 1, blobs: [manifest] } });
    expect(r.status).toBe(201);
    base = (await jsonOf(r)).id;
  }
  await q("INSERT INTO account_retention (account_id, keep_last, keep_hourly, keep_daily, keep_weekly, keep_monthly, keep_yearly, updated_at) VALUES (?1, 1, 0, 0, 0, 0, 0, 0)", acc).run();
  return { acc, pid, dev };
}
const count = async (pid: string) => (await q("SELECT COUNT(*) AS n FROM snapshots WHERE profile_id = ?1", pid).first<{ n: number }>())!.n;

/** The test env with a D1 that refuses the statements `broken` picks, when prepared or (given `args`) when bound. */
function failing(broken: (sql: string, args: unknown[] | null) => boolean): TestEnv {
  const real = baseEnv();
  const check = (sql: string, args: unknown[] | null) => {
    if (broken(sql, args)) throw new Error("broken for the test");
  };
  const prepare = (sql: string) => {
    check(sql, null);
    const s = real.DB.prepare(sql);
    const bind = s.bind.bind(s);
    s.bind = (...a: unknown[]) => (check(sql, a), bind(...a));
    return s;
  };
  const DB = { prepare, batch: (st: D1PreparedStatement[]) => real.DB.batch(st) };
  return new Proxy(real, { get: (t, k) => (k === "DB" ? DB : Reflect.get(t, k)) });
}

let accounts: Awaited<ReturnType<typeof account>>[];
beforeAll(async () => {
  accounts = [await account(), await account(), await account()];
});
const reset = async () => {
  await q("DELETE FROM server_settings WHERE key = 'prune_cursor'").run();
};

describe("the pruning of the daily job", () => {
  it("goes on after a failing account", async () => {
    await reset();
    const [a, b, c] = accounts;
    const e = failing((sql, args) => sql.includes("FROM snapshots s LEFT JOIN profiles") && args?.[0] === a!.acc);
    expect(await pruneSnapshots(e, Date.now())).toBe(4);
    expect([await count(a!.pid), await count(b!.pid), await count(c!.pid)]).toEqual([3, 1, 1]);
  });

  it("takes the accounts in turns when one run cannot do them all", async () => {
    await reset();
    accounts.push(await account(), await account());
    const left = async () => (await Promise.all(accounts.map((x) => count(x.pid)))).reduce((n, x) => n + x, 0);
    const before = await left();
    expect(await pruneSnapshots(env as any, Date.now(), null, { accounts: 1 })).toBeLessThanOrEqual(2);
    expect(await left()).toBeGreaterThanOrEqual(before - 2);
    // one account a run, and "" for snapshots without one
    for (let i = 0; i <= accounts.length; i++) await pruneSnapshots(env as any, Date.now(), null, { accounts: 1 });
    expect(await left()).toBe(accounts.length);
  });

  it("removes no more than its share in one run", async () => {
    await reset();
    accounts.push(await account());
    const pid = accounts.at(-1)!.pid;
    expect(await pruneSnapshots(env as any, Date.now(), null, { snapshots: 1 })).toBe(1);
    expect(await count(pid)).toBeGreaterThanOrEqual(2);
    expect(await pruneSnapshots(env as any, Date.now())).toBe(1);
    expect(await count(pid)).toBe(1);
  });

  it("a failing step does not stop the later ones", async () => {
    const { dev } = accounts[0]!;
    const orphan = await putBlob(dev);
    await q("UPDATE blobs SET created_at = 0, last_seen_at = 0 WHERE id = ?1", orphan).run();
    await runCron(failing((sql) => sql.includes("DELETE FROM enrollments")));
    expect(await q("SELECT 1 AS x FROM blobs WHERE id = ?1", orphan).first()).toBeNull();
  });
});
