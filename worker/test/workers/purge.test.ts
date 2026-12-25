// DESIGN section 93: deleted profiles are removed for good, and "start over with a new key".
import { env } from "cloudflare:workers";
import { describe, expect, it } from "vitest";
import { runCron } from "../../src/gc";
import { profileStub } from "../../src/profiles";
import { claimProfile, deleteNow, finishProfile, KEEP_DELETED_MS, purgeDue } from "../../src/purge";
import { advanceStartOver, beginStartOver } from "../../src/startover";
import { blobKey, ulid } from "../../src/util";
import { ADMIN, WRAPPED, call, enrollDevice as enrollOnly, ensureAccount, ensureKey, freshEmail, jsonOf, newProfile, randHex, type Dev } from "./helpers";

/** Connected as the real program does it: it asks for the account at once and names the keys it holds (none yet). */
const enrollDevice: typeof enrollOnly = async (...args) => {
  const d = await enrollOnly(...args);
  expect((await call("/api/me?held=", { token: d.access })).status).toBe(200);
  return d;
};
const q = (sql: string, ...v: unknown[]) => env.DB.prepare(sql).bind(...v);
const count = async (sql: string, ...v: unknown[]) => (await q(sql, ...v).first<{ n: number }>())!.n;
const DAY = 24 * 3600 * 1000;

interface Blob {
  id: string;
  data: Uint8Array;
}
async function put(dev: Dev, b?: Blob): Promise<Blob> {
  const blob = b ?? { id: randHex(), data: crypto.getRandomValues(new Uint8Array(64)) };
  const r = await call(`/api/blobs/${blob.id}`, { method: "PUT", token: dev.access, body: blob.data });
  expect([200, 201]).toContain(r.status);
  return blob;
}
async function commit(dev: Dev, pid: string, base: string | null, blobs: Blob[]): Promise<string> {
  const manifest = await put(dev);
  const r = await call(`/api/profiles/${pid}/layers/common/commits`, {
    method: "POST",
    token: dev.access,
    json: { base, manifest_blob: manifest.id, size: 1, blobs: blobs.map((b) => b.id) },
  });
  expect(r.status).toBe(201);
  return (await jsonOf(r)).id;
}
/** A profile with `n` versions, each with a file of its own, and one file all share. */
async function filled(dev: Dev, name: string, n = 3) {
  const pid = await newProfile(dev, name);
  const common = await put(dev);
  const blobs = [common];
  const snaps: string[] = [];
  let base: string | null = null;
  for (let i = 0; i < n; i++) {
    const own = await put(dev);
    blobs.push(own);
    base = await commit(dev, pid, base, [common, own]);
    snaps.push(base);
  }
  const manifests = (await q("SELECT manifest_blob AS id FROM snapshots WHERE profile_id = ?1", pid).all<{ id: string }>()).results.map((r) => r.id);
  return { pid, snaps, ids: [...blobs.map((b) => b.id), ...manifests], blobs };
}
async function account(name = "d") {
  const email = freshEmail("purge");
  const dev = await enrollDevice(name, email);
  return { email, dev, acc: await ensureAccount(email) };
}
const del = (email: string, pid: string, deleted = true) => call(`/app/api/profiles/${pid}`, { method: "PATCH", as: email, json: { deleted } });
/** Past the safety delay of the garbage collection. */
const age = () => q("UPDATE blobs SET created_at = 1, last_seen_at = 1").run();
const used = (acc: string) => count("SELECT used_bytes AS n FROM accounts WHERE id = ?1", acc);
const inR2 = async (ids: string[]) => (await Promise.all(ids.map((id) => env.BLOBS.head(blobKey(id))))).filter(Boolean).length;
const owned = (acc: string, ids: string[]) =>
  count("SELECT COUNT(*) AS n FROM blob_owners WHERE account_id = ?1 AND blob_id IN (SELECT value FROM json_each(?2))", acc, JSON.stringify(ids));
const rowsOf = async (pid: string, snaps: string[]) =>
  (await count("SELECT COUNT(*) AS n FROM profiles WHERE id = ?1", pid)) +
  (await count("SELECT COUNT(*) AS n FROM snapshots WHERE profile_id = ?1", pid)) +
  (await count("SELECT COUNT(*) AS n FROM layer_heads WHERE profile_id = ?1", pid)) +
  (await count("SELECT COUNT(*) AS n FROM device_variants WHERE profile_id = ?1", pid)) +
  (await count("SELECT COUNT(*) AS n FROM device_bases WHERE profile_id = ?1", pid)) +
  (await count("SELECT COUNT(*) AS n FROM profile_refs WHERE profile_id = ?1", pid)) +
  (await count("SELECT COUNT(*) AS n FROM snapshot_blobs WHERE snapshot_id IN (SELECT value FROM json_each(?1))", JSON.stringify(snaps)));
const deletedList = async (dev: Dev) => {
  const r = await call("/api/profiles/deleted", { token: dev.access });
  const b = await jsonOf(r);
  if (r.status !== 200) throw new Error(r.status + " " + JSON.stringify(b));
  return b.profiles as { id: string; gone?: boolean; name: string }[];
};

describe("a deleted profile", () => {
  it("is removed 30 days after the delete, with everything only it names; a tombstone stays", async () => {
    const { email, dev, acc } = await account();
    const gone = await filled(dev, "gone");
    const kept = await filled(dev, "kept", 1);
    // a file both profiles name, and a version a computer pins as its base
    await commit(dev, kept.pid, kept.snaps[0]!, [gone.blobs[0]!]);
    await call("/api/bases", { method: "PUT", token: dev.access, json: { bases: [{ profile_id: gone.pid, layer: "common", snapshot_id: gone.snaps[0] }] } });
    expect(await count("SELECT COUNT(*) AS n FROM device_bases WHERE profile_id = ?1", gone.pid)).toBe(1);
    expect((await del(email, gone.pid)).status).toBe(200);
    await age();

    await purgeDue(env as any, Date.now() + KEEP_DELETED_MS - DAY);
    expect(await count("SELECT COUNT(*) AS n FROM snapshots WHERE profile_id = ?1", gone.pid)).toBeGreaterThan(0);
    const listed = await jsonOf(await call("/app/api/deleted-profiles", { as: email }));
    expect(listed.profiles).toHaveLength(1);
    expect(listed.profiles[0].remove_at).toBeGreaterThan(Date.now() + KEEP_DELETED_MS - DAY);

    const before = await used(acc);
    // 31 days later (the clock of the job stays: a later one would also expire the computer's login)
    await q("UPDATE server_settings SET value = '0' WHERE key = 'purge_floor'").run();
    await q("UPDATE profiles SET deleted_at = ?1 WHERE id = ?2", Date.now() - KEEP_DELETED_MS - DAY, gone.pid).run();
    await age();
    await runCron(env as any);
    expect(await rowsOf(gone.pid, gone.snaps)).toBe(0);
    const only = gone.ids.filter((id) => id !== gone.blobs[0]!.id);
    expect(await owned(acc, only)).toBe(0);
    expect(await inR2(only)).toBe(0);
    expect(await owned(acc, [gone.blobs[0]!.id])).toBe(1); // the other profile names it too
    expect(await used(acc)).toBeLessThan(before);
    expect(await deletedList(dev)).toEqual([expect.objectContaining({ id: gone.pid, gone: true, name: "" })]);
    expect((await del(email, gone.pid, false)).status).toBe(404);
    expect((await call(`/api/snapshots/${gone.snaps[0]}`, { token: dev.access })).status).toBe(404);
    expect((await call(`/api/profiles/${kept.pid}/layers/common/head`, { token: dev.access })).status).toBe(200);
  });

  it("gets its 30 days from the first run of this version when it was deleted before", async () => {
    const { email, dev } = await account();
    const p = await filled(dev, "old", 1);
    expect(await count("SELECT COUNT(*) AS n FROM server_settings WHERE key = 'purge_floor'")).toBe(1);
    const floor = await count("SELECT CAST(value AS INTEGER) AS n FROM server_settings WHERE key = 'purge_floor'");
    await q("UPDATE profiles SET deleted_at = ?1 WHERE id = ?2", floor - 400 * DAY, p.pid).run();
    expect((await jsonOf(await call("/app/api/deleted-profiles", { as: email }))).profiles[0].remove_at).toBe(floor + KEEP_DELETED_MS);
    await purgeDue(env as any, floor + KEEP_DELETED_MS - 1000);
    expect(await count("SELECT COUNT(*) AS n FROM profiles WHERE id = ?1", p.pid)).toBe(1);
    await purgeDue(env as any, floor + KEEP_DELETED_MS + 1000);
    expect(await count("SELECT COUNT(*) AS n FROM profiles WHERE id = ?1", p.pid)).toBe(0);
  });

  it("can be undone until it is removed, and a race leaves no half profile", async () => {
    const { email, dev, acc } = await account();
    for (let i = 0; i < 8; i++) {
      const p = await filled(dev, "race" + i, 2);
      await del(email, p.pid);
      const undo = () => del(email, p.pid, false);
      const purge = () => deleteNow(env as any, acc, p.pid, email).catch((e) => e);
      const [u] = i % 2 ? await Promise.all([undo(), purge()]) : (await Promise.all([purge(), undo()])).reverse() as [Response, unknown];
      const alive = await count("SELECT COUNT(*) AS n FROM profiles WHERE id = ?1", p.pid);
      if (alive) {
        expect((u as Response).status).toBe(200);
        expect(await count("SELECT COUNT(*) AS n FROM profiles WHERE id = ?1 AND deleted_at IS NULL", p.pid)).toBe(1);
        expect(await count("SELECT COUNT(*) AS n FROM snapshots WHERE profile_id = ?1", p.pid)).toBe(2);
        expect(await count("SELECT COUNT(*) AS n FROM removed_profiles WHERE id = ?1", p.pid)).toBe(0);
      } else {
        expect([404, 409]).toContain((u as Response).status);
        expect(await rowsOf(p.pid, p.snaps)).toBe(0);
      }
    }
    // both orders, one after the other
    const p = await filled(dev, "order", 1);
    await del(email, p.pid);
    await del(email, p.pid, false);
    expect(await claimProfile(env as any, p.pid, "system", Date.now())).toBe(false);
    await del(email, p.pid);
    expect(await claimProfile(env as any, p.pid, "system", Date.now())).toBe(true);
    expect((await del(email, p.pid, false)).status).toBe(404);
  });

  it("is removed in steps: interrupted, it shows nowhere and the next run finishes", async () => {
    const { email, dev } = await account();
    const p = await filled(dev, "steps", 5);
    await del(email, p.pid);
    await claimProfile(env as any, p.pid, email, Date.now());
    expect(await finishProfile(env as any, p.pid, { steps: 2, chunk: 1 })).toBe(false);
    expect(await count("SELECT COUNT(*) AS n FROM snapshots WHERE profile_id = ?1", p.pid)).toBe(3);
    expect((await call(`/api/snapshots/${p.snaps[0]}`, { token: dev.access })).status).toBe(404);
    expect((await call(`/app/api/profiles/${p.pid}/layers/common/snapshots`, { as: email })).status).toBe(404);
    expect((await jsonOf(await call("/app/api/deleted-profiles", { as: email }))).profiles).toEqual([]);
    await runCron(env as any);
    expect(await rowsOf(p.pid, p.snaps)).toBe(0);
    expect(await count("SELECT done AS n FROM removed_profiles WHERE id = ?1", p.pid)).toBe(1);
  });

  it("is removed at once with Delete now, by its own signed-in person only", async () => {
    const { email, dev, acc } = await account();
    const p = await filled(dev, "now", 2);
    const route = `/app/api/profiles/${p.pid}`;
    expect((await call(route, { method: "DELETE", as: email })).status).toBe(409); // not deleted
    await del(email, p.pid);
    const other = await account();
    expect((await call(route, { method: "DELETE", as: other.email })).status).toBe(404);
    expect((await call(route, { method: "DELETE", token: dev.access })).status).not.toBe(200);
    expect((await call(route, { method: "DELETE", as: email, headers: { origin: "https://evil.example.org" } })).status).toBe(403);
    await age();
    const r = await call(route, { method: "DELETE", as: email });
    expect(await jsonOf(r)).toEqual({ ok: true, done: true });
    expect(await rowsOf(p.pid, p.snaps)).toBe(0);
    expect(await inR2(p.ids)).toBe(0);
    expect(await used(acc)).toBe(0);
    expect(await count("SELECT COUNT(*) AS n FROM audit_log WHERE action = 'profile.purge' AND target = ?1 AND actor_email = ?2", p.pid, email)).toBe(1);
    expect((await call(route, { method: "DELETE", as: email })).status).toBe(200); // asked again
    // a commit that was let in before the removal writes nothing
    const late = await profileStub(env as any, p.pid).commit({ profileId: p.pid, layer: "common", deviceId: dev.deviceId, base: null, mergeParent: null, manifestBlob: randHex(), size: 1, blobs: [] });
    expect(late.status).not.toBe("ok");
    expect(await rowsOf(p.pid, p.snaps)).toBe(0);
  });
});

const status = async (email: string) => jsonOf(await call("/app/api/start-over", { as: email }));
/** Every connected computer, as the person confirms each on the page. */
const connected = async (acc: string) => (await q("SELECT id FROM devices WHERE account_id = ?1 AND revoked_at IS NULL", acc).all<{ id: string }>()).results.map((r) => r.id);
const start = async (email: string, name: string) =>
  call("/app/api/start-over", { method: "POST", as: email, json: { account_name: name, without_key: await connected(await ensureAccount(email)) } });
const revoke = (email: string, did: string) => call(`/app/api/devices/${did}`, { method: "DELETE", as: email });
const firstKey = (dev: Dev) => call("/api/keys", { method: "POST", token: dev.access, json: { key_id: ulid(), wrapped: WRAPPED, verifier_hash: randHex() } });
const meOf = async (dev: Dev) => jsonOf(await call("/api/me", { token: dev.access }));

/** An account whose only computer with the key is revoked and a second one waiting; with a claim by another account. */
async function lost() {
  const a = await account("old-desktop");
  const p1 = await filled(a.dev, "Work");
  const p2 = await filled(a.dev, "Home", 1);
  const p3 = await filled(a.dev, "Old", 1);
  await del(a.email, p3.pid);
  const loose = await put(a.dev); // uploaded, never committed
  const b = await account("other");
  const theirs = await filled(b.dev, "Theirs", 1);
  const shared = await put(b.dev, p1.blobs[1]); // identical bytes: both own it
  await commit(b.dev, theirs.pid, theirs.snaps[0]!, [shared]);
  const kid = (await meOf(a.dev)).account.primary_key_id as string;
  await q("INSERT INTO key_endorsements (key_id, endorsed_by, account_id, endorsement, created_by_device, created_at) VALUES (?1, 'x', ?2, 'y', 'z', 0)", kid, a.acc).run();
  await q("INSERT INTO key_verifier_votes (key_id, device_id, hash, created_at) VALUES (?1, ?2, 'h', 0)", kid, a.dev.deviceId).run();
  const waiting = await enrollDevice("new-laptop", a.email);
  await revoke(a.email, a.dev.deviceId);
  const name = (await status(a.email)).account_name as string;
  const ids = [...p1.ids, ...p2.ids, ...p3.ids, loose.id].filter((id) => id !== shared.id);
  return { ...a, waiting, p: [p1, p2, p3], theirs, shared, ids, kid, other: b, name };
}

/** Nothing old is left or readable, and the other account is untouched. */
async function nothingLeft(x: Awaited<ReturnType<typeof lost>>) {
  const all = [...x.ids, x.shared.id];
  expect(await owned(x.acc, all)).toBe(0);
  expect(await count("SELECT COUNT(*) AS n FROM blob_owners WHERE account_id = ?1", x.acc)).toBe(0);
  expect(await inR2(x.ids)).toBe(0);
  expect(await count("SELECT COUNT(*) AS n FROM blobs WHERE id IN (SELECT value FROM json_each(?1))", JSON.stringify(x.ids))).toBe(0);
  for (const id of all) expect((await call(`/api/blobs/${id}`, { token: x.waiting.access })).status).toBe(404);
  const bundle = new Uint8Array(await (await call("/api/blobs/get", { method: "POST", token: x.waiting.access, json: { ids: all.slice(0, 8) } })).arrayBuffer());
  expect(bundle.byteLength).toBe(8 * 36); // headers only: every one is missing
  for (const p of x.p) {
    expect(await rowsOf(p.pid, p.snaps)).toBe(0);
    expect((await call(`/api/profiles/${p.pid}/layers/common/head`, { token: x.waiting.access })).status).toBe(404);
    expect((await call(`/api/profiles/${p.pid}/layers/common/snapshots`, { token: x.waiting.access })).status).toBe(404);
    expect((await call(`/app/api/profiles/${p.pid}/layers/common/snapshots`, { as: x.email })).status).toBe(404);
    for (const s of p.snaps) expect((await call(`/api/snapshots/${s}`, { token: x.waiting.access })).status).toBe(404);
  }
  expect((await jsonOf(await call("/api/profiles", { token: x.waiting.access }))).profiles).toEqual([]);
  expect((await jsonOf(await call("/app/api/overview", { as: x.email }))).profiles).toEqual([]);
  for (const t of ["account_keys", "key_endorsements"]) expect(await count(`SELECT COUNT(*) AS n FROM ${t} WHERE account_id = ?1`, x.acc)).toBe(0);
  for (const t of ["device_keys", "key_verifier_votes"]) expect(await count(`SELECT COUNT(*) AS n FROM ${t} WHERE key_id = ?1`, x.kid)).toBe(0);
  expect((await deletedList(x.waiting)).map((d) => [d.id, d.gone]).sort()).toEqual(x.p.map((p) => [p.pid, true]).sort());
  // the other account
  expect((await call(`/api/blobs/${x.shared.id}`, { token: x.other.dev.access })).status).toBe(200);
  for (const id of x.theirs.ids) expect((await call(`/api/blobs/${id}`, { token: x.other.dev.access })).status).toBe(200);
  expect(await count("SELECT COUNT(*) AS n FROM snapshots WHERE profile_id = ?1", x.theirs.pid)).toBe(2);
  expect(await used(x.acc)).toBe(0);
}

describe("start over with a new key", () => {
  it("is refused while a computer has the key, and names it", async () => {
    const { email, dev } = await account("kitchen");
    await ensureKey(dev);
    const s = await status(email);
    expect(s).toMatchObject({ can_start: false, has_key: true, running: false });
    expect(s.holders).toEqual([{ id: dev.deviceId, name: "kitchen" }]);
    const r = await start(email, s.account_name);
    expect(r.status).toBe(409);
    expect(await jsonOf(r)).toMatchObject({ error: "key_not_lost", computers: ["kitchen"] });
  });

  it("counts a computer without a registered copy that uploaded with the key", async () => {
    const { email, dev } = await account("unregistered");
    await filled(dev, "p", 1);
    await q("DELETE FROM device_keys WHERE device_id = ?1", dev.deviceId).run();
    expect((await status(email)).holders.map((h: { name: string }) => h.name)).toEqual(["unregistered"]);
    await revoke(email, dev.deviceId);
    expect((await status(email)).can_start).toBe(true);
  });

  it("needs the account's name and a signed-in person", async () => {
    const x = await lost();
    expect((await start(x.email, "wrong")).status).toBe(400);
    expect((await call("/app/api/start-over", { method: "POST", token: x.waiting.access, json: { account_name: x.name } })).status).not.toBe(200);
    expect((await call("/app/api/start-over", { method: "POST", as: x.email, json: { account_name: x.name }, headers: { origin: "https://evil.example.org" } })).status).toBe(403);
    expect((await status(x.email)).deletes.sort()).toEqual(["Home", "Old", "Work"]);
    expect(await count("SELECT COUNT(*) AS n FROM profiles WHERE account_id = ?1", x.acc)).toBe(3);
  });

  it("deletes everything the lost key protects, then takes a new first key", async () => {
    const x = await lost();
    expect((await firstKey(x.waiting)).status).toBe(409);
    expect(await jsonOf(await start(x.email, x.name))).toEqual({ ok: true, running: false });
    await nothingLeft(x);
    expect(await count("SELECT COUNT(*) AS n FROM audit_log WHERE action = 'account.start_over' AND target = ?1 AND actor_email = ?2", x.acc, x.email)).toBe(1);
    expect((await meOf(x.waiting)).account.has_key).toBe(false);
    expect((await firstKey(x.waiting)).status).toBe(201);
    await newProfile(x.waiting, "fresh");
    expect((await start(x.email, x.name)).status).toBe(409); // the new key is held
  });

  it("goes on after every interruption and takes no key before it is done", async () => {
    const x = await lost();
    await beginStartOver(env as any, x.acc, x.email, await connected(x.acc));
    let rounds = 0;
    for (;;) {
      expect((await status(x.email)).running).toBe(true);
      expect((await meOf(x.waiting)).account.has_key).toBe(true); // keeps waiting
      expect((await firstKey(x.waiting)).status).toBe(409);
      expect((await jsonOf(await call("/api/profiles", { token: x.waiting.access }))).profiles).toEqual([]);
      if (await advanceStartOver(env as any, x.acc, { steps: 1, chunk: 1, blobs: 2 })) break;
      expect(++rounds).toBeLessThan(100);
    }
    expect(rounds).toBeGreaterThan(5);
    await nothingLeft(x);
    expect((await firstKey(x.waiting)).status).toBe(201);
  });

  it("is finished by the daily job when nobody keeps the page open, also after a half-done delete", async () => {
    const x = await lost();
    await beginStartOver(env as any, x.acc, x.email, await connected(x.acc));
    // interrupted between marking the blobs and deleting the objects
    const broken = new Proxy(env as any, {
      get: (t, k) => (k === "BLOBS" ? new Proxy(t.BLOBS, { get: (b, m) => (m === "delete" ? async () => Promise.reject(new Error("r2 away")) : Reflect.get(b, m).bind(b)) }) : Reflect.get(t, k)),
    });
    await expect(advanceStartOver(broken, x.acc)).rejects.toThrow("r2 away");
    expect((await status(x.email)).running).toBe(true);
    expect((await firstKey(x.waiting)).status).toBe(409);
    // the daily job comes a day later: the broken run's hold on the marks has passed
    await q("UPDATE blobs SET finish_until = 0").run();
    await runCron(env as any);
    expect((await status(x.email)).running).toBe(false);
    await nothingLeft(x);
  });

  it("removes only what the lost key protects after a merge, and blocks another merge meanwhile", async () => {
    const a = await account("lost-one");
    const gone = await filled(a.dev, "Old account", 1);
    const b = await account("kept-one");
    const kept = await filled(b.dev, "Current", 2);
    const merge = () => call(`/app/api/admin/accounts/${b.acc}/merge`, { method: "POST", as: ADMIN, json: { source: a.acc } });
    expect((await merge()).status).toBe(200);
    const lostKid = (await meOf(a.dev)).keys[0].key_id as string;
    const keptKid = (await meOf(b.dev)).keys[0].key_id as string;
    await q("UPDATE accounts SET primary_key_id = ?1 WHERE id = ?2", lostKid, b.acc).run();
    await revoke(b.email, a.dev.deviceId);
    // after a merge a computer's word about its keys counts again once it has said it anew
    expect((await status(b.email)).can_start).toBe(false);
    expect((await call(`/api/me?held=${keptKid}`, { token: b.dev.access })).status).toBe(200);
    const s = await status(b.email);
    expect(s).toMatchObject({ can_start: true, deletes: ["Old account"], keeps: ["Current"] });
    await age();
    await beginStartOver(env as any, b.acc, b.email, await connected(b.acc));
    const c = await account();
    expect((await call(`/app/api/admin/accounts/${c.acc}/merge`, { method: "POST", as: ADMIN, json: { source: b.acc } })).status).toBe(409);
    const inFlight = await put(b.dev); // an upload of the computer that has the other key
    expect(await advanceStartOver(env as any, b.acc)).toBe(true);
    expect(await rowsOf(gone.pid, gone.snaps)).toBe(0);
    expect(await inR2(gone.ids)).toBe(0);
    expect(await owned(b.acc, gone.ids)).toBe(0);
    expect(await inR2([...kept.ids, inFlight.id])).toBe(kept.ids.length + 1);
    expect(await owned(b.acc, [...kept.ids, inFlight.id])).toBe(kept.ids.length + 1);
    const me = await meOf(b.dev);
    expect(me.account.primary_key_id).toBe(keptKid);
    expect(me.account.key_ids).toEqual([keptKid]);
    expect((await call(`/api/profiles/${kept.pid}/layers/common/head`, { token: b.dev.access })).status).toBe(200);
  });
});
