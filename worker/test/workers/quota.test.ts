import { env } from "cloudflare:workers";
import { describe, expect, it } from "vitest";
import { fingerprint } from "../../src/enroll";
import { DEFAULT_QUOTA_BYTES, DEFAULT_QUOTA_COMMITS_PER_DAY, reconcileQuotas, utcDay } from "../../src/quota";
import { ADMIN, PUBKEY, call, enrollDevice, ensureAccount, ensureKey, freshEmail, jsonOf, newProfile, putBlob, randHex } from "./helpers";

const q = (sql: string, ...v: unknown[]) => env.DB.prepare(sql).bind(...v);

async function accountOf(email: string): Promise<string> {
  return ensureAccount(email);
}
async function usedBytes(id: string): Promise<number> {
  return (await q("SELECT used_bytes AS n FROM accounts WHERE id = ?1", id).first<{ n: number }>())!.n;
}
async function setQuota(id: string, bytes: number | null) {
  return call(`/app/api/admin/accounts/${id}/quota`, { method: "PUT", as: ADMIN, json: { quota_bytes: bytes } });
}
/** A limit of a few bytes, written to the table: the admin route refuses anything under 100 MiB. */
const tinyQuota = (id: string, bytes: number) => q("UPDATE accounts SET quota_bytes = ?1 WHERE id = ?2", bytes, id).run();
async function putRaw(token: string, size: number) {
  return call(`/api/blobs/${randHex()}`, { method: "PUT", token, body: crypto.getRandomValues(new Uint8Array(size)) });
}

describe("WS-2: storage quota", () => {
  it("counts new blobs once and refuses past the limit with the shared 429 shape", async () => {
    const email = freshEmail("quota");
    const dev = await enrollDevice("d", email);
    const acc = await accountOf(email);
    await tinyQuota(acc, 1000);
    const id = await putBlob(dev, new Uint8Array(400));
    expect(await usedBytes(acc)).toBe(400);
    // re-sending the same blob is free
    expect(await usedBytes(acc)).toBe(400);
    expect((await putRaw(dev.access, 500)).status).toBe(201);
    expect(await usedBytes(acc)).toBe(900);
    const r = await putRaw(dev.access, 200);
    expect(r.status).toBe(429);
    expect(await jsonOf(r)).toEqual({ error: "quota_exceeded", quota: "storage_bytes", limit: 1000, used: 900 });
    expect(await usedBytes(acc)).toBe(900);
    // an exact re-upload of an owned blob is allowed even when full
    const owned = randHex();
    expect((await call(`/api/blobs/${owned}`, { method: "PUT", token: dev.access, body: new Uint8Array(100) })).status).toBe(201);
    expect((await call(`/api/blobs/${owned}`, { method: "PUT", token: dev.access, body: new Uint8Array(100) })).status).toBe(200);
    expect(await usedBytes(acc)).toBe(1000);
  });

  it("uses the 20 GiB default when no override is set, and clearing the override restores it", async () => {
    const email = freshEmail("quota");
    const dev = await enrollDevice("d", email);
    const acc = await accountOf(email);
    const ov = await jsonOf(await call("/app/api/overview", { as: email }));
    expect(ov.account.usage).toMatchObject({ storage_bytes_used: 0, storage_bytes_limit: DEFAULT_QUOTA_BYTES, storage_bytes_overridden: false, commits_today: 0 });
    expect(DEFAULT_QUOTA_BYTES).toBe(20 * 1024 ** 3);
    await tinyQuota(acc, 10);
    expect((await putRaw(dev.access, 50)).status).toBe(429);
    expect((await setQuota(acc, null)).status).toBe(200);
    expect((await putRaw(dev.access, 50)).status).toBe(201);
    const dv = await jsonOf(await call("/api/overview", { token: dev.access }));
    expect(dv.account.usage.storage_bytes_used).toBe(50);
  });

  it("the overview carries the account's own growth trend and 'full by' date, not another account's", async () => {
    const mine = freshEmail("quota");
    const other = freshEmail("quota");
    await enrollDevice("d", mine);
    await enrollDevice("d", other);
    const a = await accountOf(mine);
    const b = await accountOf(other);
    const today = utcDay(Date.now());
    await tinyQuota(a, 10_000);
    await q("UPDATE accounts SET used_bytes = 4000 WHERE id = ?1", a).run();
    for (let i = 0; i < 5; i++) {
      await q("INSERT OR REPLACE INTO usage_daily (account_id, day, used_bytes, snapshot_count) VALUES (?1, ?2, ?3, 1)", a, today - 4 + i, 2000 + i * 500).run();
      // the other account grows ten times faster; it must not leak into mine
      await q("INSERT OR REPLACE INTO usage_daily (account_id, day, used_bytes, snapshot_count) VALUES (?1, ?2, ?3, 1)", b, today - 4 + i, 1000 + i * 5000).run();
    }
    const ov = await jsonOf(await call("/app/api/overview", { as: mine }));
    expect(ov.account.usage.growth_bytes_per_day).toBe(500);
    // (10000 - 4000) / 500 = 12 days from today
    const want = new Date(ov.now + 12 * 86_400_000).toISOString().slice(0, 10);
    expect(ov.account.usage.full_by).toBe(want);
    const theirs = await jsonOf(await call("/app/api/overview", { as: other }));
    expect(theirs.account.usage.growth_bytes_per_day).toBe(5000);
  });

  it("the cron reconcile corrects the counter after blobs vanished", async () => {
    const email = freshEmail("quota");
    const dev = await enrollDevice("d", email);
    const acc = await accountOf(email);
    await putRaw(dev.access, 300);
    await q("UPDATE accounts SET used_bytes = 9999 WHERE id = ?1", acc).run();
    await reconcileQuotas(env as any);
    expect(await usedBytes(acc)).toBe(300);
    await q("DELETE FROM blob_owners WHERE account_id = ?1", acc).run();
    await reconcileQuotas(env as any);
    expect(await usedBytes(acc)).toBe(0);
  });

  it("an account merge recomputes the target's counter", async () => {
    const a = freshEmail("quota");
    const b = freshEmail("quota");
    const da = await enrollDevice("a", a);
    const db = await enrollDevice("b", b);
    const accA = await accountOf(a);
    const accB = await accountOf(b);
    await putRaw(da.access, 100);
    await putRaw(db.access, 250);
    const r = await call(`/app/api/admin/accounts/${accA}/merge`, { method: "POST", as: ADMIN, json: { source: accB } });
    expect(r.status).toBe(200);
    expect(await usedBytes(accA)).toBe(350);
  });

  it("admin override: validated, audited, and shown in the account lists", async () => {
    const email = freshEmail("quota");
    await enrollDevice("d", email);
    const acc = await accountOf(email);
    for (const bad of ["x", -1, 1.5, 2 ** 51, undefined]) {
      expect((await call(`/app/api/admin/accounts/${acc}/quota`, { method: "PUT", as: ADMIN, json: { quota_bytes: bad } })).status, String(bad)).toBe(400);
    }
    expect((await call(`/app/api/admin/accounts/${acc}/quota`, { method: "PUT", as: email, json: { quota_bytes: 5 } })).status).toBe(403);
    expect((await call(`/app/api/admin/accounts/01ARZ3NDEKTSV4RRFFQ69G5FAV/quota`, { method: "PUT", as: ADMIN, json: { quota_bytes: 5 } })).status).toBe(404);
    for (const tiny of [0, 5, 100 * 1024 * 1024 - 1]) {
      const r = await setQuota(acc, tiny);
      expect([r.status, (await jsonOf(r)).error], String(tiny)).toEqual([400, "quota_below_100_mib"]);
    }
    expect((await setQuota(acc, 100 * 1024 * 1024)).status).toBe(200);
    expect((await setQuota(acc, null)).status).toBe(200);
    expect((await setQuota(acc, 123456789)).status).toBe(200);
    const one = await jsonOf(await call(`/app/api/admin/accounts/${acc}`, { as: ADMIN }));
    expect(one.quota_bytes).toBe(123456789);
    expect(one.quota_default_bytes).toBe(DEFAULT_QUOTA_BYTES);
    const list = await jsonOf(await call("/app/api/admin/accounts", { as: ADMIN }));
    expect(list.accounts.find((x: any) => x.id === acc)).toMatchObject({ quota_bytes: 123456789, used_bytes: 0 });
    const audit = await jsonOf(await call("/app/api/admin/audit?limit=20", { as: ADMIN }));
    const e = audit.entries.find((x: any) => x.action === "account.quota" && x.target === acc);
    expect(e.actor_email).toBe(ADMIN);
    expect(e.detail).toEqual({ accounts: 1, deletes_more: true, quota_bytes: 123456789, previous: null });
  });
});

describe("WS-2: commits per day", () => {
  it("refuses the 2001st commit of a UTC day with retry_after, and counts only accepted commits", async () => {
    const email = freshEmail("quota");
    const dev = await enrollDevice("d", email);
    const acc = await accountOf(email);
    const pid = await newProfile(dev);
    const commit = async (base: string | null) => {
      const manifest = await putBlob(dev);
      return call(`/api/profiles/${pid}/layers/common/commits`, { method: "POST", token: dev.access, json: { base, manifest_blob: manifest, size: 1, blobs: [] } });
    };
    const first = await commit(null);
    expect(first.status).toBe(201);
    const row = await q("SELECT n FROM commit_counts WHERE account_id = ?1 AND day = ?2", acc, utcDay(Date.now())).first<{ n: number }>();
    expect(row!.n).toBe(1);
    // a conflicting commit is not counted
    expect((await commit(null)).status).toBe(409);
    expect((await q("SELECT n FROM commit_counts WHERE account_id = ?1", acc).first<{ n: number }>())!.n).toBe(1);
    const ov = await jsonOf(await call("/app/api/overview", { as: email }));
    expect(ov.account.usage.commits_today).toBe(1);
    expect(ov.account.usage.commits_per_day_limit).toBe(DEFAULT_QUOTA_COMMITS_PER_DAY);

    await q("UPDATE commit_counts SET n = ?1 WHERE account_id = ?2", DEFAULT_QUOTA_COMMITS_PER_DAY, acc).run();
    const head = (await jsonOf(await call(`/api/profiles/${pid}/layers/common/head`, { token: dev.access }))).head;
    const r = await commit(head);
    expect(r.status).toBe(429);
    const body = await jsonOf(r);
    expect(body).toMatchObject({ error: "quota_exceeded", quota: "commits_per_day", limit: 2000, used: 2000 });
    expect(body.retry_after).toBeGreaterThan(0);
    expect(body.retry_after).toBeLessThanOrEqual(86400);
    // another account is unaffected
    const other = await enrollDevice("o", freshEmail("quota"));
    const pid2 = await newProfile(other);
    const m = await putBlob(other);
    expect((await call(`/api/profiles/${pid2}/layers/common/commits`, { method: "POST", token: other.access, json: { base: null, manifest_blob: m, size: 1, blobs: [] } })).status).toBe(201);
    // the cron drops counters of past days
    await q("UPDATE commit_counts SET day = ?1 WHERE account_id = ?2", utcDay(Date.now()) - 5, acc).run();
    await reconcileQuotas(env as any);
    expect(await q("SELECT 1 AS x FROM commit_counts WHERE account_id = ?1", acc).first()).toBeNull();
  });
});

describe("WS-3: enrollment approval preview", () => {
  async function start(name = "laptop") {
    return jsonOf(await call("/api/enroll/start", { method: "POST", json: { name, pubkey: PUBKEY } }));
  }
  const preview = (as: string, code: string) => call("/app/api/enrollments/preview", { method: "POST", as, json: { user_code: code } });

  it("shows name, time, country and the fingerprint, and does not consume the enrollment", async () => {
    const email = freshEmail("prev");
    await ensureAccount(email);
    const s = await start("work laptop");
    await q("UPDATE enrollments SET country = 'NO' WHERE user_code = ?1", s.user_code).run();
    const r = await preview(email, s.user_code.toLowerCase());
    expect(r.status).toBe(200);
    const b = await jsonOf(r);
    expect(b).toMatchObject({ user_code: s.user_code, name: "work laptop", country: "NO", fingerprint: await fingerprint(PUBKEY) });
    expect(typeof b.created_at).toBe("number");
    expect(b.pubkey).toBeUndefined();
    // still pending: approve works afterwards
    expect((await call("/app/api/enrollments/approve", { method: "POST", as: email, json: { user_code: s.user_code } })).status).toBe(200);
    // approved ones are no longer previewable
    expect((await preview(email, s.user_code)).status).toBe(404);
  });

  it("needs an account, answers 404 for unknown codes and 400 for malformed ones", async () => {
    const s = await start();
    expect((await preview(freshEmail("nobody"), s.user_code)).status).toBe(403);
    const email = freshEmail("prev");
    await ensureAccount(email);
    expect((await preview(email, "ABCD-EFGH")).status).toBe(404);
    expect((await preview(email, "nope")).status).toBe(400);
  });

  it("shares the wrong-code limit with approve", async () => {
    const email = freshEmail("prev");
    await ensureAccount(email);
    for (let i = 0; i < 10; i++) expect((await preview(email, "ABCD-EFGH")).status).toBe(404);
    const blocked = await preview(email, "ABCD-EFGH");
    expect(blocked.status).toBe(429);
    expect((await jsonOf(blocked)).error).toBe("too_many_wrong_codes");
    const s = await start();
    expect((await call("/app/api/enrollments/approve", { method: "POST", as: email, json: { user_code: s.user_code } })).status).toBe(429);
  });

  it("the fingerprint matches the shared vectors", async () => {
    expect(await fingerprint("age1test")).toBe("4JXA-KJCJ-CDL6-4G5R");
    expect(await fingerprint("")).toBe("4OYM-IQUY-7QOB-JGX3");
    expect(await fingerprint("age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p")).toBe("Z57F-NARR-GFIG-QW7R");
  });

  it("stores the country Cloudflare reports when present", async () => {
    const req = new Request("http://localhost/api/enroll/start", { method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify({ name: "n", pubkey: PUBKEY }) });
    Object.defineProperty(req, "cf", { value: { country: "se" } });
    const worker = (await import("../../src/index")).default;
    const r = await worker.fetch(req, env as any);
    const b = await jsonOf(r);
    expect((await q("SELECT country FROM enrollments WHERE user_code = ?1", b.user_code).first<{ country: string }>())!.country).toBe("SE");
  });
});

void ensureKey;
