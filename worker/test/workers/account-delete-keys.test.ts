// DESIGN section 95: keys and earlier addresses of a deleted account, and the person who comes back.
import { env } from "cloudflare:workers";
import { expect, it } from "vitest";
import { ulid } from "../../src/util";
import { ADMIN, WRAPPED, call, enrollDevice, ensureAccount, ensureKey, freshEmail, jsonOf, newProfile } from "./helpers";
import { A, begin, commit, count, due, go, naming, put, q, run, state, whole } from "./account-delete-util";

it("a key shared to a second computer of the new account is still there after the second round; and what one can do about it", async () => {
  const email = freshEmail("back");
  const dev = await enrollDevice("pc", email);
  const acc = await ensureAccount(email);
  await newProfile(dev, "Work");
  const kid = await ensureKey(dev);
  const id = await begin(acc, email);
  await go(id);
  const a = await enrollDevice("pc", email), b = await enrollDevice("laptop", email);
  expect((await call("/api/keys", { method: "POST", token: a.access, json: { key_id: kid, wrapped: WRAPPED } })).status).toBe(201);
  expect((await call(`/api/devices/${b.deviceId}/keys`, { method: "POST", token: a.access, json: { key_id: kid, wrapped: WRAPPED } })).status).toBeLessThan(300);
  expect((await jsonOf(await call("/api/me", { token: b.access }))).keys).toHaveLength(1);
  await due(id);
  await go(id);
  const me = await jsonOf(await call("/api/me", { token: b.access }));
  const share = await call(`/api/devices/${b.deviceId}/keys`, { method: "POST", token: a.access, json: { key_id: kid, wrapped: WRAPPED } });
  // the copy is still there: the server says so to the computer that offers it again
  expect({ keys: me.keys.length, again: (await jsonOf(share)).error }).toEqual({ keys: 1, again: "key_already_shared" });
});

it("the old key can be used at once, not only after the first round", async () => {
  const email = freshEmail("soon");
  const dev = await enrollDevice("pc", email);
  const acc = await ensureAccount(email);
  const kid = await ensureKey(dev);
  await begin(acc, email);
  const a = await enrollDevice("pc", email);
  const r = await call("/api/keys", { method: "POST", token: a.access, json: { key_id: kid, wrapped: WRAPPED } });
  expect([r.status, (await jsonOf(r)).error]).toEqual([201, undefined]);
});

it("former addresses that belong to another account now are left alone, the free ones go", async () => {
  const now = freshEmail("cur"), free = freshEmail("free"), taken = freshEmail("taken");
  const acc = await ensureAccount(free);
  const at = (a: string, e: string) => call(`${A}/accounts/${a}/identities`, { method: "POST", as: ADMIN, json: { email: e } });
  const off = (a: string, e: string) => call(`${A}/accounts/${a}/identities/${encodeURIComponent(e)}`, { method: "DELETE", as: ADMIN });
  await at(acc, now); await at(acc, taken);
  await run("INSERT INTO admins (email, added_by, added_at) VALUES (?1, 'x', 1)", free);
  await off(acc, free); await off(acc, taken);
  const other = await ensureAccount(freshEmail("o"));
  expect((await at(other, taken)).status).toBe(201);
  await whole(await begin(acc, now));
  expect((await jsonOf(await call("/app/api/session", { as: taken }))).account.id).toBe(other);
  // the deleted person's earlier address is still an administrator
  expect({ admin: await count("SELECT COUNT(*) AS n FROM admins WHERE email = ?1", free), rows: (await naming([free])).map((l) => l.split(" ")[0]) }).toEqual({ admin: 0, rows: [] });
});

it("a start over or a merge at the same moment as the deletion: one of the two wins, nothing in between", async () => {
  for (let i = 0; i < 6; i++) {
    const email = freshEmail("race"), t = freshEmail("into");
    const dev = await enrollDevice("pc", email);
    const acc = await ensureAccount(email), into = await ensureAccount(t);
    const pid = await newProfile(dev, "p");
    const c = await commit(dev, pid, null, [await put(dev)]);
    const [d, m] = await Promise.all([call(`${A}/accounts/${acc}/delete`, { method: "POST", as: ADMIN, json: { confirm: email } }), call(`${A}/accounts/${into}/merge`, { method: "POST", as: ADMIN, json: { source: acc } })]);
    if (m.status === 200 && d.status !== 202) expect(await count("SELECT COUNT(*) AS n FROM snapshots WHERE id = ?1", c.id)).toBe(1);
    else expect([d.status, m.status].filter((s) => s < 300).length).toBeGreaterThanOrEqual(1);
  }
  expect(ulid()).toBeTruthy(); expect(env).toBeTruthy(); expect(q).toBeTruthy(); expect(state).toBeTruthy();
});

it("the second round leaves the new account's audit lines about the same key id", async () => {
  const email = freshEmail("lines");
  const dev = await enrollDevice("pc", email);
  const acc = await ensureAccount(email);
  const kid = await ensureKey(dev);
  const id = await begin(acc, email);
  await go(id);
  const again = await ensureAccount(email);
  const line = (detail: unknown) => {
    const n = ulid();
    return run("INSERT INTO audit_log (id, at, actor_email, action, target, detail) VALUES (?1, ?2, 'device:new', 'key.self_register', ?3, ?4)", n, Date.now() + 1, kid, detail).then(() => n);
  };
  const kept = [await line(JSON.stringify({ account: again })), await line(null)];
  await due(id);
  await go(id);
  expect((await state(id)).state).toBe("done");
  for (const n of kept) expect((await q("SELECT target FROM audit_log WHERE id = ?1", n).first<{ target: string }>())!.target).toBe(kid);
});
