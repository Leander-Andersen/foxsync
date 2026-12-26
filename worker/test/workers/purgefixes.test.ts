// DESIGN section 93: when in doubt, "start over" refuses; nothing it does not own is ever deleted.
import { env } from "cloudflare:workers";
import { createExecutionContext, waitOnExecutionContext } from "cloudflare:test";
import { describe, expect, it } from "vitest";
import { gcBlobs, runCron } from "../../src/gc";
import worker from "../../src/index";
import { claimProfile, finishProfile } from "../../src/purge";
import { advanceStartOver } from "../../src/startover";
import { blobKey, ulid } from "../../src/util";
import { ADMIN, ORIGIN, WRAPPED, baseEnv, call, enrollDevice as enrollOnly, ensureAccount, ensureKey, freshEmail, jsonOf, newProfile, randHex, type Dev } from "./helpers";

/** Connected as the real program does it: it asks for the account at once and names the keys it holds (none yet). */
const enrollDevice: typeof enrollOnly = async (...args) => {
  const d = await enrollOnly(...args);
  expect((await call("/api/me?held=", { token: d.access })).status).toBe(200);
  return d;
};
const q = (sql: string, ...v: unknown[]) => env.DB.prepare(sql).bind(...v);
const count = async (sql: string, ...v: unknown[]) => (await q(sql, ...v).first<{ n: number }>())!.n;
const put = async (dev: Dev, id = randHex(), data = crypto.getRandomValues(new Uint8Array(64))) => {
  const r = await call(`/api/blobs/${id}`, { method: "PUT", token: dev.access, body: data });
  return { id, data, status: r.status };
};
async function commit(dev: Dev, pid: string, base: string | null, blobs: string[]) {
  const m = await put(dev);
  const r = await call(`/api/profiles/${pid}/layers/common/commits`, { method: "POST", token: dev.access, json: { base, manifest_blob: m.id, size: 1, blobs } });
  return { status: r.status, id: (await jsonOf(r)).id as string, manifest: m.id };
}
const status = async (email: string) => jsonOf(await call("/app/api/start-over", { as: email }));
const connected = async (email: string) =>
  (await q("SELECT d.id AS id FROM devices d JOIN identities i ON i.account_id = d.account_id WHERE i.email = ?1 AND d.revoked_at IS NULL", email).all<{ id: string }>()).results.map((r) => r.id);
/** The request of the page, with every connected computer ticked unless told otherwise. */
const start = async (email: string, without?: string[], e = baseEnv()) =>
  call("/app/api/start-over", { method: "POST", as: email, json: { account_name: (await status(email)).account_name, without_key: without ?? (await connected(email)) } }, e);
const revoke = (email: string, did: string) => call(`/app/api/devices/${did}`, { method: "DELETE", as: email });
const age = () => q("UPDATE blobs SET created_at = 1, last_seen_at = 1").run();
const hex = () => randHex(32);
const propose = (dev: Dev, kid: string, h: string) => call(`/api/keys/${kid}/verifier`, { method: "POST", token: dev.access, json: { verifier_hash: h } });
const pending = async (email: string) => (await jsonOf(await call("/app/api/keys/pending-verifiers", { as: email }))).pending;
const accept = (email: string, kid: string, device_id: string) => call(`/app/api/keys/${kid}/verifier/accept`, { method: "POST", as: email, json: { device_id } });

/** An account with a key without a check value (made before 0.5.1) and a profile "Work" with one version. */
async function oldAccount() {
  const email = freshEmail("fix");
  const a = await enrollDevice("old-desktop", email);
  const kid = await ensureKey(a);
  const acc = await ensureAccount(email);
  await q("UPDATE account_keys SET verifier_hash = NULL, created_by_device = NULL WHERE key_id = ?1", kid).run();
  const pid = await newProfile(a, "Work");
  await q("UPDATE profiles SET created_by = NULL WHERE id = ?1", pid).run();
  const file = await put(a);
  const c = await commit(a, pid, null, [file.id]);
  return { email, a, acc, kid, pid, file, snap: c.id };
}
/** The only computer with the key is revoked. */
async function lost() {
  const x = await oldAccount();
  await revoke(x.email, x.a.deviceId);
  return x;
}
const refusedFor = async (email: string, name: string) => {
  const s = await status(email);
  expect(s.can_start).toBe(false);
  expect(s.holders.map((h: { name: string }) => h.name)).toContain(name);
  const r = await start(email);
  expect(r.status).toBe(409);
  expect((await jsonOf(r)).computers).toContain(name);
  expect(await count("SELECT COUNT(*) AS n FROM profiles WHERE name = 'Work' AND account_id = (SELECT account_id FROM identities WHERE email = ?1)", email)).toBe(1);
};

describe("P1: any sign of the key on a connected computer blocks", () => {
  it("a computer that only ever received (it reports a base)", async () => {
    const x = await oldAccount();
    const b = await enrollDevice("receiver", x.email);
    await q("INSERT INTO device_bases (device_id, profile_id, layer, snapshot_id, reported_at) VALUES (?1, ?2, 'common', ?3, 1)", b.deviceId, x.pid, x.snap).run();
    await revoke(x.email, x.a.deviceId);
    await refusedFor(x.email, "receiver");
  });

  it("a computer with a linked folder whose uploads were folded away", async () => {
    const x = await oldAccount();
    const b = await enrollDevice("months-off", x.email);
    await call("/api/devices/me/variants", { method: "PUT", token: b.access, json: [{ profile_id: x.pid, family: "firefox", local_name: "default", last_push_at: 5 }] });
    await revoke(x.email, x.a.deviceId);
    await refusedFor(x.email, "months-off");
  });

  it("a computer that synced, with nothing left that says with which key", async () => {
    const x = await oldAccount();
    const b = await enrollDevice("synced-once", x.email);
    await call("/api/devices/me/synced", { method: "POST", token: b.access, json: { at: 5 } });
    await revoke(x.email, x.a.deviceId);
    await refusedFor(x.email, "synced-once");
  });

  it("a computer whose only upload was folded away, or whose folder was unlinked since", async () => {
    const x = await oldAccount();
    const b = await enrollDevice("folded", x.email);
    const c = await enrollDevice("unlinked", x.email);
    await commit(b, x.pid, x.snap, []);
    await call("/api/devices/me/variants", { method: "PUT", token: c.access, json: [{ profile_id: x.pid, family: "firefox", local_name: "default", last_apply_at: 5 }] });
    await call("/api/devices/me/variants", { method: "PUT", token: c.access, json: [] });
    await q("DELETE FROM snapshots WHERE device_id = ?1", b.deviceId).run();
    await revoke(x.email, x.a.deviceId);
    await refusedFor(x.email, "folded");
    await refusedFor(x.email, "unlinked");
  });

  it("a computer that only says which keys it holds", async () => {
    const x = await oldAccount();
    const b = await enrollDevice("cli-only", x.email);
    expect((await call(`/api/me?held=${x.kid},nonsense,${ulid()}`, { token: b.access })).status).toBe(200);
    await revoke(x.email, x.a.deviceId);
    await refusedFor(x.email, "cli-only");
  });

  it("a computer whose proposal for the check value was removed", async () => {
    const x = await oldAccount();
    const b = await enrollDevice("proposer", x.email);
    await revoke(x.email, x.a.deviceId);
    expect((await propose(b, x.kid, hex())).status).toBe(200);
    expect((await accept(x.email, x.kid, b.deviceId)).status).toBe(200);
    await refusedFor(x.email, "proposer");
  });

  it("every other connected computer must be ticked, exactly the current set", async () => {
    const x = await lost();
    const b = await enrollDevice("waiting-1", x.email);
    const s = await status(x.email);
    expect(s.can_start).toBe(true);
    expect(s.confirm.map((c: { name: string }) => c.name)).toEqual(["waiting-1"]);
    expect(s.removed.map((c: { name: string }) => c.name)).toEqual(["old-desktop"]);
    const none = await start(x.email, []);
    expect(none.status).toBe(409);
    expect(await jsonOf(none)).toMatchObject({ error: "computers_not_confirmed", computers: ["waiting-1"] });
    expect((await start(x.email, [b.deviceId, ulid()])).status).toBe(409);
    const late = await enrollDevice("approved-meanwhile", x.email);
    expect((await start(x.email, [b.deviceId])).status).toBe(409);
    expect((await call(`/api/profiles/${x.pid}/layers/common/head`, { token: late.access })).status).toBe(200);
    expect((await start(x.email, [b.deviceId, late.deviceId])).status).toBe(200);
    expect((await call(`/api/profiles/${x.pid}/layers/common/head`, { token: late.access })).status).toBe(404);
  });

  it.each([
    ["a sign that the key is used", (x: { kid: string }, b: Dev) => q("INSERT INTO device_keys (device_id, key_id, wrapped) VALUES (?1, ?2, ?3)", b.deviceId, x.kid, WRAPPED)],
    ["a computer approved just now", (x: { acc: string }) => q("INSERT INTO devices (id, name, pubkey, created_at, account_id) VALUES (?1, 'new', 'x', 1, ?2)", ulid(), x.acc)],
  ])("the batch that starts the deletion looks again: %s", async (_, arrives) => {
    const x = await lost();
    const b = await enrollDevice("late", x.email);
    // it arrives after the first look, right before the batch
    let done = false;
    const r = await start(x.email, undefined, before("INSERT INTO key_resets", async () => {
      done = true;
      await arrives(x, b).run();
    }));
    expect(done).toBe(true);
    expect(r.status).toBe(409);
    expect(await count("SELECT COUNT(*) AS n FROM profiles WHERE account_id = ?1", x.acc)).toBe(1);
  });
});

/** An environment that runs `during` once, right before the first batch that has a statement starting like `sql`. */
function before(sql: string, during: () => Promise<void>) {
  const e = baseEnv();
  let armed = false,
    done = false;
  return {
    ...e,
    DB: new Proxy(e.DB, {
      get: (t, k) => {
        if (k === "prepare")
          return (s: string) => {
            if (s.trimStart().startsWith(sql)) armed = true;
            return t.prepare(s);
          };
        if (k === "batch")
          return async (stmts: D1PreparedStatement[]) => {
            if (armed && !done) {
              done = true;
              await during();
            }
            return t.batch(stmts);
          };
        return Reflect.get(t, k).bind(t);
      },
    }),
  } as typeof e;
}

describe("M4: a key without a check value whose holder has no copy", () => {
  async function connectedAgain() {
    const x = await lost();
    const solo = await enrollDevice("solo", x.email);
    return { ...x, solo };
  }
  it("may propose, and only the owner makes it count", async () => {
    const x = await connectedAgain();
    const h = hex();
    expect(await jsonOf(await propose(x.solo, x.kid, h))).toEqual({ ok: true, pending: true });
    const p = await pending(x.email);
    expect(p).toMatchObject([{ key_id: x.kid, unregistered: true, devices: [{ device_name: "solo" }] }]);
    expect((await accept(x.email, x.kid, x.solo.deviceId)).status).toBe(200);
    expect(await count("SELECT COUNT(*) AS n FROM account_keys WHERE key_id = ?1 AND verifier_hash = ?2", x.kid, h)).toBe(1);
  });
  it("two of them never agree it in, and a wrong one neither replaces nor blocks the right one", async () => {
    const x = await connectedAgain();
    const rogue = await enrollDevice("rogue", x.email);
    const wrong = hex(), right = hex();
    await propose(rogue, x.kid, wrong);
    const second = await enrollDevice("rogue-2", x.email);
    await propose(second, x.kid, wrong);
    expect(await count("SELECT COUNT(*) AS n FROM account_keys WHERE key_id = ?1 AND verifier_hash IS NOT NULL", x.kid)).toBe(0);
    expect((await propose(x.solo, x.kid, right)).status).toBe(200);
    expect((await pending(x.email)).map((g: { disagree: boolean }) => g.disagree)).toEqual([true, true]);
    expect((await accept(x.email, x.kid, x.solo.deviceId)).status).toBe(200);
    expect((await propose(rogue, x.kid, wrong)).status).toBe(403);
    expect(await count("SELECT COUNT(*) AS n FROM account_keys WHERE key_id = ?1 AND verifier_hash = ?2", x.kid, right)).toBe(1);
  });
  it("not while a connected computer has a copy, and such a proposal then does not count", async () => {
    const x = await oldAccount();
    const other = await enrollDevice("no-copy", x.email);
    expect((await propose(other, x.kid, hex())).status).toBe(403);
    await q("DELETE FROM device_keys WHERE key_id = ?1", x.kid).run();
    expect((await propose(other, x.kid, hex())).status).toBe(200);
    await q("INSERT INTO device_keys (device_id, key_id, wrapped) VALUES (?1, ?2, ?3)", x.a.deviceId, x.kid, WRAPPED).run();
    expect(await pending(x.email)).toEqual([]);
    expect((await accept(x.email, x.kid, other.deviceId)).status).toBe(404);
  });
  it("never for a key that has a check value", async () => {
    const x = await connectedAgain();
    await q("UPDATE account_keys SET verifier_hash = ?2 WHERE key_id = ?1", x.kid, hex()).run();
    expect((await propose(x.solo, x.kid, hex())).status).toBe(403);
  });
});

/** An environment whose first object delete waits for `during`. */
function slowDelete(during: () => Promise<void>) {
  const e = baseEnv();
  let done = false;
  return {
    ...e,
    BLOBS: new Proxy(e.BLOBS, {
      get: (b, m) =>
        m === "delete"
          ? async (keys: string | string[]) => {
              if (!done) {
                done = true;
                await during();
              }
              return b.delete(keys);
            }
          : Reflect.get(b, m).bind(b),
    }),
  } as typeof e;
}

describe("P2: a second upload of the same bytes always survives", () => {
  /** A marked-by-the-daily-job blob of another account, and an account about to start over. */
  async function two() {
    const other = await enrollDevice("bystander", freshEmail("other"));
    await ensureKey(other);
    const pid = await newProfile(other, "Theirs");
    await age();
    const x = await lost();
    const fresh = await put(other);
    await q("UPDATE blobs SET created_at = 1, last_seen_at = 1 WHERE id = ?1", fresh.id).run();
    return { other, pid, x, blob: fresh };
  }
  const survives = async (t: Awaited<ReturnType<typeof two>>) => {
    expect((await put(t.other, t.blob.id, t.blob.data)).status).toBeLessThan(300);
    expect((await commit(t.other, t.pid, null, [t.blob.id])).status).toBe(201);
  };
  const there = async (t: Awaited<ReturnType<typeof two>>) => expect((await call(`/api/blobs/${t.blob.id}`, { token: t.other.access })).status).toBe(200);

  it("a start over while the daily job is deleting", async () => {
    const t = await two();
    await gcBlobs(
      slowDelete(async () => {
        expect((await start(t.x.email)).status).toBe(200);
        // refused until the daily job is done with it; with a second finisher this got through, then was deleted
        const r = await put(t.other, t.blob.id, t.blob.data);
        if (r.status < 300) await commit(t.other, t.pid, null, [t.blob.id]);
      }) as any,
      Date.now(),
    );
    if ((await count("SELECT COUNT(*) AS n FROM snapshot_blobs WHERE blob_id = ?1", t.blob.id)) === 0) await survives(t);
    await there(t);
  });

  it("the daily job while a start over is deleting its own", async () => {
    const t = await two();
    await age();
    const waiting = await enrollDevice("waiting", t.x.email);
    let during = 0;
    const e = slowDelete(async () => {
      // the daily job comes by: what the start over holds is left alone, and nothing can be uploaded over it
      await gcBlobs(env as any, Date.now());
      during = (await put(waiting, t.x.file.id, t.x.file.data)).status;
    });
    await start(t.x.email, undefined, e);
    expect(during).toBe(503);
    expect((await put(t.other, t.x.file.id, t.x.file.data)).status).toBeLessThan(300);
    expect((await call(`/api/blobs/${t.x.file.id}`, { token: t.other.access })).status).toBe(200);
  });

  it("a mark another finisher holds is not deleted by a second, and the reset waits for it", async () => {
    const x = await lost();
    let midway: boolean | undefined;
    await start(x.email, undefined, slowDelete(async () => {
      midway = await advanceStartOver(env as any, x.acc);
      expect(await env.BLOBS.head(blobKey(x.file.id))).not.toBeNull();
    }) as any);
    expect(midway).toBe(false);
    expect((await status(x.email)).running).toBe(false);
  });
});

describe("P3 to P7", () => {
  it("P3: files of a profile whose removal was interrupted go with the start over", async () => {
    const x = await oldAccount();
    const b = await enrollDevice("second", x.email);
    const s = await q("SELECT id FROM devices WHERE id = ?1", b.deviceId).first();
    expect(s).not.toBeNull();
    // a second key, kept, with a computer that has it
    const kid2 = ulid();
    await q("INSERT INTO account_keys (key_id, account_id, created_at) VALUES (?1, ?2, 1)", kid2, x.acc).run();
    await q("INSERT INTO device_keys (device_id, key_id, wrapped) VALUES (?1, ?2, ?3)", b.deviceId, kid2, WRAPPED).run();
    await q("UPDATE profiles SET deleted_at = 1 WHERE id = ?1", x.pid).run();
    await claimProfile(env as any, x.pid, x.email, Date.now());
    await finishProfile(env as any, x.pid, { steps: 0 }); // interrupted before the rows
    await revoke(x.email, x.a.deviceId);
    expect((await start(x.email)).status).toBe(200);
    while ((await status(x.email)).running) await advanceStartOver(env as any, x.acc);
    expect((await call(`/api/blobs/${x.file.id}`, { token: b.access })).status).toBe(404);
  });

  it("P4: after a rollback that took a first key, the reset ends and the new upload stays", async () => {
    const x = await lost();
    const w = await enrollDevice("waiting", x.email);
    await start(x.email, undefined, { ...baseEnv(), BLOBS: new Proxy(env.BLOBS, { get: (b, m) => (m === "delete" ? async () => Promise.reject(new Error("away")) : Reflect.get(b, m).bind(b)) }) } as any);
    expect((await status(x.email)).running).toBe(true);
    await q("UPDATE blobs SET finish_until = 0").run();
    // what the Worker of 0.12.0-b.5 does: it knows no reset and takes a first key, then an upload begins
    const kid = ulid();
    await env.DB.batch([
      q("INSERT INTO account_keys (key_id, account_id, created_at, created_by_device) VALUES (?1, ?2, 1, ?3)", kid, x.acc, w.deviceId),
      q("INSERT INTO device_keys (device_id, key_id, wrapped) VALUES (?1, ?2, ?3)", w.deviceId, kid, WRAPPED),
      q("UPDATE accounts SET primary_key_id = ?1 WHERE id = ?2", kid, x.acc),
    ]);
    const upload = await put(w);
    let rounds = 0;
    while (!(await advanceStartOver(env as any, x.acc))) expect(++rounds).toBeLessThan(5);
    expect((await call(`/api/blobs/${upload.id}`, { token: w.access })).status).toBe(200);
  });

  it("P5: once it began, no answer says nothing was deleted", async () => {
    const x = await lost();
    const w = await enrollDevice("waiting", x.email);
    // an upload that lands just before the last step
    let done = false;
    const r = await start(x.email, [w.deviceId], before("DELETE FROM key_resets", async () => {
      done = true;
      const late = randHex();
      await q("INSERT INTO blobs (id, size, created_at, last_seen_at) VALUES (?1, 1, 1, 1)", late).run();
      await q("INSERT INTO blob_owners (account_id, blob_id) VALUES (?1, ?2)", x.acc, late).run();
    }));
    expect(done).toBe(true);
    expect(await jsonOf(r)).toEqual({ ok: true, running: true });
  });

  it("P5a: the key polling of a waiting computer finishes it", async () => {
    const x = await lost();
    const w = await enrollDevice("waiting", x.email);
    await start(x.email, undefined, { ...baseEnv(), BLOBS: new Proxy(env.BLOBS, { get: (b, m) => (m === "delete" ? async () => Promise.reject(new Error("away")) : Reflect.get(b, m).bind(b)) }) } as any);
    await q("UPDATE blobs SET finish_until = 0").run();
    const ctx = createExecutionContext();
    const r = await worker.fetch(new Request(ORIGIN + "/api/me", { headers: { authorization: `Bearer ${w.access}` } }), baseEnv(), ctx);
    expect(r.status).toBe(200);
    await waitOnExecutionContext(ctx);
    expect(await count("SELECT COUNT(*) AS n FROM key_resets WHERE account_id = ?1", x.acc)).toBe(0);
  });

  it("P7: the names of removed profiles leave the audit log, the lines stay", async () => {
    const x = await oldAccount();
    await call(`/app/api/profiles/${x.pid}`, { method: "PATCH", as: x.email, json: { name: "Secret project" } });
    await call(`/app/api/profiles/${x.pid}`, { method: "PATCH", as: x.email, json: { deleted: true } });
    await revoke(x.email, x.a.deviceId);
    const lines = () => count("SELECT COUNT(*) AS n FROM audit_log WHERE target = ?1", x.pid);
    const before = await lines();
    expect((await start(x.email)).status).toBe(200);
    expect(await lines()).toBe(before);
    expect(await count("SELECT COUNT(*) AS n FROM audit_log WHERE detail LIKE '%Secret project%' OR (target = ?1 AND detail LIKE '%Work%')", x.pid)).toBe(0);
  });
});

const silentFor = async (email: string, name: string) => {
  const s = await status(email);
  expect(s.can_start).toBe(false);
  expect(s.unknown.map((c: { name: string }) => c.name)).toEqual([name]);
  const r = await start(email);
  expect(r.status).toBe(409);
  expect(await jsonOf(r)).toMatchObject({ error: "computers_cannot_say", computers: [name] });
};
const me = (dev: Dev, query: string) => call(`/api/me${query}`, { token: dev.access });

describe("second round", () => {
  it("R2-1: a computer whose program never said which keys it holds blocks, ticked or not", async () => {
    const x = await lost();
    const b = await enrollOnly("older", x.email);
    expect((await me(b, "")).status).toBe(200);
    await silentFor(x.email, "older");
    expect((await me(b, "?held=")).status).toBe(200);
    expect((await status(x.email)).can_start).toBe(true);
    await q("UPDATE devices SET keys_reported_at = ?1 WHERE id = ?2", Date.now() - 31 * 24 * 3600_000, b.deviceId).run();
    await silentFor(x.email, "older");
    expect((await me(b, "?held=")).status).toBe(200);
    expect((await start(x.email)).status).toBe(200);
  });

  it("R2-1: checked inside the batch that starts it", async () => {
    const x = await lost();
    const b = await enrollDevice("goes-quiet", x.email);
    const e = before("INSERT INTO key_resets", async () => void (await q("UPDATE devices SET keys_reported_at = NULL WHERE id = ?1", b.deviceId).run()));
    expect((await start(x.email, undefined, e)).status).toBe(409);
    expect(await count("SELECT COUNT(*) AS n FROM profiles WHERE id = ?1", x.pid)).toBe(1);
  });

  it("R2-1: what was said before the accounts were merged does not count", async () => {
    const x = await lost();
    const other = freshEmail("merged");
    const b = await enrollDevice("came-along", other);
    const source = await ensureAccount(other);
    expect((await call(`/app/api/admin/accounts/${x.acc}/merge`, { method: "POST", as: ADMIN, json: { source } })).status).toBe(200);
    await silentFor(x.email, "came-along");
    expect((await me(b, "?held=")).status).toBe(200);
    expect((await status(x.email)).can_start).toBe(true);
  });

  it("R2-1: a refused registration of a key without a check value is a sign", async () => {
    const x = await oldAccount();
    const b = await enrollDevice("tried", x.email);
    expect((await call(`/api/keys/${x.kid}/self`, { method: "POST", token: b.access, json: { wrapped: WRAPPED, verifier: hex() } })).status).toBe(409);
    await revoke(x.email, x.a.deviceId);
    await refusedFor(x.email, "tried");
  });

  it("R2-2: after a reset of a wrong accepted value, the right computer registers", async () => {
    const x = await lost();
    const bad = await enrollDevice("wrong", x.email);
    const good = await enrollDevice("right", x.email);
    const self = async (d: Dev, v: string) => (await call(`/api/keys/${x.kid}/self`, { method: "POST", token: d.access, json: { wrapped: WRAPPED, verifier: v } })).status;
    const hashOf = async (v: string) => [...new Uint8Array(await crypto.subtle.digest("SHA-256", new Uint8Array(v.match(/../g)!.map((h) => parseInt(h, 16)))))].map((n) => n.toString(16).padStart(2, "0")).join("");
    const wrong = hex(), real = hex();
    expect((await propose(bad, x.kid, await hashOf(wrong))).status).toBe(200);
    expect((await accept(x.email, x.kid, bad.deviceId)).status).toBe(200);
    expect(await self(bad, wrong)).toBe(201);
    expect(await self(good, real)).toBe(403);
    expect((await call(`/app/api/admin/accounts/${x.acc}/keys/${x.kid}/verifier/reset`, { method: "POST", as: ADMIN, json: { force: true } })).status).toBe(200);
    expect(await count("SELECT COUNT(*) AS n FROM device_keys WHERE device_id = ?1", bad.deviceId)).toBe(0);
    expect((await propose(good, x.kid, await hashOf(real))).status).toBe(200);
    expect((await accept(x.email, x.kid, good.deviceId)).status).toBe(200);
    expect(await self(good, real)).toBe(201);
  });

  it("R2-5: a computer with more keys than it can name blocks", async () => {
    const x = await lost();
    const b = await enrollDevice("many-keys", x.email);
    expect((await me(b, `?held=${ulid()}&more=1`)).status).toBe(200);
    await silentFor(x.email, "many-keys");
    // and more than the server takes is "more" too
    expect((await me(b, "?held=")).status).toBe(200);
    expect((await me(b, "?held=" + Array.from({ length: 101 }, () => ulid()).join(","))).status).toBe(200);
    await silentFor(x.email, "many-keys");
  });

  it("R2-6: removed profiles without a version count against a poll's steps", async () => {
    const x = await lost();
    for (let i = 0; i < 12; i++) await q("INSERT INTO removed_profiles (id, account_id, deleted_at, removed_at) VALUES (?1, ?2, 1, 1)", ulid(), x.acc).run();
    await q("INSERT INTO key_resets (account_id, started_at, actor, full) VALUES (?1, 1, 'x', 0)", x.acc).run();
    expect(await advanceStartOver(env, x.acc, { steps: 4 })).toBe(false);
    expect(await count("SELECT COUNT(*) AS n FROM removed_profiles WHERE account_id = ?1 AND done = 0", x.acc)).toBe(8);
  });
});
