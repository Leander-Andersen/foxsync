// DESIGN section 95: what a deletion must not touch, of another account or of the person's new one.
import { env } from "cloudflare:workers";
import { describe, expect, it, vi } from "vitest";
import { ulid } from "../../src/util";
import { ADMIN, WRAPPED, call, enrollDevice, ensureAccount, ensureKey, freshEmail, jsonOf, newProfile } from "./helpers";
import { A, begin, commit, count, due, go, inR2, naming, oldMerge, put, q, run, state, whole } from "./account-delete-util";

describe("the person's new account", () => {
  it("keeps its wrapped key when the computer is connected again with the old recovery key", async () => {
    const email = freshEmail("back");
    const dev = await enrollDevice("pc", email);
    const acc = await ensureAccount(email);
    const pid = await newProfile(dev, "Work");
    await commit(dev, pid, null, [await put(dev)]);
    const kid = await ensureKey(dev);
    const id = await begin(acc, email);
    await go(id); // first round over, the second waits 20 minutes
    const dev2 = await enrollDevice("pc", email); // invited again at once
    // what the program does with a recovery key on an account without a key (installRecovered, enroll.go)
    const r = await call("/api/keys", { method: "POST", token: dev2.access, json: { key_id: kid, wrapped: WRAPPED } });
    expect(r.status).toBe(201);
    expect((await jsonOf(await call("/api/me", { token: dev2.access }))).keys).toHaveLength(1);
    await due(id);
    await go(id);
    expect((await state(id)).state).toBe("done");
    const me = await jsonOf(await call("/api/me", { token: dev2.access }));
    expect(me.account.has_key).toBe(true);
    expect(me.keys).toHaveLength(1);
  });

  it("keeps who changed what when the person is an administrator again", async () => {
    const email = freshEmail("adm");
    const acc = await ensureAccount(email);
    await run("INSERT INTO admins (email, added_by, added_at) VALUES (?1, 'x', 1)", email);
    const id = await begin(acc, email);
    await go(id);
    await ensureAccount(email);
    expect((await call(`${A}/admins`, { method: "POST", as: ADMIN, json: { email } })).status).toBeLessThan(300);
    const other = freshEmail("byhim");
    await call("/app/api/signup", { method: "POST", as: other });
    expect((await call(`${A}/signups/${encodeURIComponent(other)}/approve`, { method: "POST", as: email, json: {} })).status).toBe(201);
    await due(id);
    await go(id);
    expect((await q("SELECT decided_by FROM signup_requests WHERE email = ?1", other).first<any>()).decided_by).toBe(email);
  });
});

describe("another account", () => {
  it("is not put on the way off the login list because an old invitation names both addresses", async () => {
    // invited with two addresses; the second one is now another person's
    const x = freshEmail("inv"), y = freshEmail("ali");
    const accX = await ensureAccount(x);
    const accY = await ensureAccount(y);
    await run(
      `INSERT INTO invites (email, alias, name, created_at, created_by, expires_at, account_id, mail_state, list_state, list_added_by_us, alias_added_by_us, used_at)
       VALUES (?1, ?2, 'n', 1, ?3, 2, ?4, 'sent', 'done', 1, 1, 1)`, x, y, ADMIN, accX);
    await begin(accX, x);
    expect(accY).toBeTruthy();
    expect((await q("SELECT email FROM access_list_removals WHERE email IN (?1, ?2)", x, y).all()).results).toEqual([{ email: x }]);
    // that foxsync put the other address on the list stays noted, now as that person's
    expect(await q("SELECT alias, account_id, list_added_by_us FROM invites WHERE email = ?1", y).first()).toEqual({ alias: null, account_id: accY, list_added_by_us: 1 });
  });

  it("an open invitation of somebody else survives when its second address belongs to the deleted account", async () => {
    const mine = freshEmail("mine"), other = freshEmail("waits");
    const acc = await ensureAccount(mine);
    await run(
      `INSERT INTO invites (email, alias, name, created_at, created_by, expires_at, account_id, mail_state, list_state, list_added_by_us, alias_added_by_us)
       VALUES (?1, ?2, 'n', 1, ?3, ?4, NULL, 'sent', 'done', 1, 0)`, other, mine, ADMIN, Date.now() + 1e9);
    await begin(acc, mine);
    expect(await q("SELECT alias, account_id FROM invites WHERE email = ?1", other).first()).toEqual({ alias: null, account_id: null });
  });

  it("keeps its versions and keys when an older Worker merged the account into it in between", async () => {
    const gone = freshEmail("half"), stays = freshEmail("target");
    const dev = await enrollDevice("a", gone);
    const acc = await ensureAccount(gone);
    const pid = await newProfile(dev, "Shop");
    const c = await commit(dev, pid, null, [await put(dev)]);
    const kid = await ensureKey(dev);
    const t = await enrollDevice("b", stays);
    const tacc = await ensureAccount(stays);
    await ensureKey(t);
    const id = await begin(acc, gone);
    // the first run stops after noting the ids, before the profile is touched
    const DB = {
      prepare: (sql: string) => {
        if (sql.includes("INSERT OR IGNORE INTO removed_profiles")) throw new Error("stopped here");
        return env.DB.prepare(sql);
      },
      batch: (l: D1PreparedStatement[]) => env.DB.batch(l),
    };
    vi.spyOn(console, "error").mockImplementation(() => {});
    await go(id, new Proxy(env, { get: (t, k) => (k === "DB" ? DB : Reflect.get(t, k)) }) as unknown as Env);
    vi.restoreAllMocks();
    expect((await state(id)).ids).toContain(pid);
    expect(await count("SELECT COUNT(*) AS n FROM profiles WHERE id = ?1", pid)).toBe(1);
    await oldMerge(acc, tacc);
    await due(id);
    await go(id);
    await due(id);
    await go(id);
    expect((await state(id)).state).toBe("done");
    expect(await count("SELECT COUNT(*) AS n FROM snapshots WHERE id = ?1", c.id)).toBe(1);
    expect(await count("SELECT COUNT(*) AS n FROM layer_heads WHERE profile_id = ?1", pid)).toBe(1);
    expect(await inR2([c.manifest])).toBe(1);
    // the page can tell that this deletion did not get everything
    expect((await jsonOf(await call(`${A}/deletions/${id}`, { as: ADMIN }))).merged_away).toBe(true);
    expect(await count("SELECT COUNT(*) AS n FROM account_keys k WHERE account_id = ?1 AND NOT EXISTS (SELECT 1 FROM device_keys d WHERE d.key_id = k.key_id)", tacc)).toBe(0);
  });

  it("the same between two profiles: the one not yet reached loses its versions", async () => {
    const gone = freshEmail("half"), stays = freshEmail("target");
    const dev = await enrollDevice("a", gone);
    const acc = await ensureAccount(gone);
    await newProfile(dev, "One");
    const id = await begin(acc, gone);
    // 51 profiles: a slice tombstones 50, the last one is still a profile when the older Worker runs
    const pids = Array.from({ length: 60 }, () => ulid()).sort();
    for (const p of pids) {
      await run("INSERT INTO profiles (id, name, account_id, created_at) VALUES (?1, ?1, ?2, 1)", p, acc);
      await run("INSERT INTO snapshots (id, profile_id, layer, device_id, manifest_blob, size, created_at) VALUES (?1, ?2, 'common', ?3, 'x', 1, 1)", ulid(), p, dev.deviceId);
    }
    await (await import("../../src/accountDelete")).advanceDeletion(env as any, id, Date.now() + 60_000, { steps: 1 });
    const tacc = await ensureAccount(stays);
    await oldMerge(acc, tacc);
    const left = (await q("SELECT id FROM profiles WHERE account_id = ?1", tacc).all<{ id: string }>()).results.map((r) => r.id);
    expect(left.length).toBeGreaterThan(0);
    const versions = () => count("SELECT COUNT(*) AS n FROM snapshots WHERE profile_id IN (SELECT id FROM profiles WHERE account_id = ?1)", tacc);
    const before = await versions();
    for (let i = 0; i < 3; i++) { await due(id); await go(id); }
    expect(await versions()).toBe(before);
  });

  it("two accounts that share a file, both deleted at the same moment: the file goes, a third holder keeps it", async () => {
    const mk = async (n: string) => { const e = freshEmail(n); const d = await enrollDevice(n, e); return { e, d, acc: await ensureAccount(e), pid: await newProfile(d, n) }; };
    const [a, b, c] = [await mk("sa"), await mk("sb"), await mk("sc")];
    const data = crypto.getRandomValues(new Uint8Array(64));
    const two = await put(a.d, undefined, data), three = await put(a.d, undefined, data);
    await put(b.d, two, data); await put(b.d, three, data); await put(c.d, three, data);
    await commit(a.d, a.pid, null, [two, three]); await commit(b.d, b.pid, null, [two, three]); await commit(c.d, c.pid, null, [three]);
    const [x, y] = [await begin(a.acc, a.e), await begin(b.acc, b.e)];
    await Promise.all([go(x), go(y)]);
    await due(x); await due(y);
    await run("UPDATE blobs SET finish_until = 0 WHERE finisher IS NOT NULL");
    await Promise.all([go(x), go(y)]);
    expect([(await state(x)).state, (await state(y)).state]).toEqual(["done", "done"]);
    expect(await inR2([two])).toBe(0);
    expect(await inR2([three])).toBe(1);
    expect((await call(`/api/blobs/${three}`, { token: c.d.access })).status).toBe(200);
  });

  it("equal names and an id that begins like another", async () => {
    const e1 = freshEmail("same"), e2 = freshEmail("same");
    const a1 = await ensureAccount(e1, "Same Name"), a2 = await ensureAccount(e2, "Same Name");
    const near = a1.slice(0, 25) + (a1.endsWith("A") ? "B" : "A");
    await run("INSERT INTO accounts (id, name, created_at) VALUES (?1, 'Same Name', 1)", near);
    await run("INSERT INTO audit_log (id, at, actor_email, action, target, detail) VALUES (?1, 5, ?2, 'account.rename', ?3, ?4)", ulid(), "x" + e1, near, JSON.stringify({ email: "x" + e1, n: "Same Name" }));
    const before = await naming([near, a2, e2, "x" + e1]);
    await whole(await begin(a1, e1));
    expect(await naming([near, a2, e2, "x" + e1])).toEqual(before);
  });

  it("an address that moved to another account keeps working there, with its lines", async () => {
    const e1 = freshEmail("mv"), moved = freshEmail("moved"), e2 = freshEmail("mv");
    const a1 = await ensureAccount(e1), a2 = await ensureAccount(e2);
    const at = (acc: string, email: string) => call(`${A}/accounts/${acc}/identities`, { method: "POST", as: ADMIN, json: { email } });
    expect((await at(a1, moved)).status).toBe(201);
    expect((await call(`${A}/accounts/${a1}/identities/${encodeURIComponent(moved)}`, { method: "DELETE", as: ADMIN })).status).toBe(200);
    expect((await at(a2, moved)).status).toBe(201);
    await call("/app/api/account", { method: "PATCH", as: moved, json: { name: "Second" } });
    await whole(await begin(a1, e1));
    expect((await jsonOf(await call("/app/api/session", { as: moved }))).account.id).toBe(a2);
    expect(await count("SELECT COUNT(*) AS n FROM audit_log WHERE actor_email = ?1 AND target = ?2", moved, a2)).toBe(1);
  });
});

