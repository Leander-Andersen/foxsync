// What was tried and held (and F11, which fails on 08b3ba1).
import { env } from "cloudflare:workers";
import { beforeEach, describe, expect, it } from "vitest";
import { runCron } from "../../src/gc";
import { reconcileQuotas } from "../../src/quota";
import { pruneSnapshots } from "../../src/prune";
import { ulid } from "../../src/util";
import { A, B, DAY, E, GIB, MIB, OFF, account, adm, agreed, count, group, hold, hooked, members, ok, pass, q, reset, setDef } from "./backupreview_lib";
import { call, enrollDevice } from "./helpers";
beforeEach(reset);
describe("the wait", () => {
  it("F11: an account at its limit keeps syncing while a change of the rules waits", async () => {
    const s = await account(6);
    await setDef({ keep_last: 50 }, 100 * MIB); await pass(2 * DAY);
    await q("UPDATE blobs SET size = ?1 WHERE id IN (SELECT blob_id FROM blob_owners WHERE account_id = ?2) AND size = 1000", 20 * MIB, s.acc).run();
    await q("UPDATE accounts SET used_bytes = (SELECT SUM(size) FROM blobs b JOIN blob_owners o ON o.blob_id = b.id WHERE o.account_id = ?1) WHERE id = ?1", s.acc).run();
    await setDef({ keep_last: 40 }, 100 * MIB); // changes nothing for this account's six versions
    await q("UPDATE blobs SET created_at = 1, last_seen_at = 1").run(); // past the collector's day of grace
    await runCron(E, Date.now());
    await reconcileQuotas(E);
    const up = await call(`/api/blobs/${"ab".repeat(32)}`, { method: "PUT", token: s.dev.access, body: new Uint8Array(1000) });
    console.log("F11 after the nightly run: versions", await count(s.pid), "upload", up.status, await up.text());
    expect(up.status).toBeLessThan(300);
    expect(await count(s.pid)).toBeLessThan(6);
  });
  it("several small steps: each is asked for, and the wait starts again with each", async () => {
    const s = await account(6);
    await setDef({ keep_last: 6 }); await pass(2 * DAY);
    for (const n of [5, 4, 3]) {
      expect((await adm(`${A}/retention`, "PUT", { default: { ...OFF, keep_last: n, limit_bytes: 20 * GIB }, v: 2 })).status).toBe(409);
      await setDef({ keep_last: n });
      expect(await hold(s.acc)).toBeGreaterThan(Date.now() + DAY - 60_000);
      await pass(DAY / 4);
      expect(await pruneSnapshots(E, Date.now(), s.acc)).toBe(0);
    }
    const cs = (await ok(`${B}/changes`)).changes;
    expect((await adm(`${B}/changes/${cs[1].id}/cancel`, "POST", {})).status).toBe(409);
    expect(await count(s.pid)).toBe(6);
  });
  it("cancel leaves the wait in place, and two cancels at once do it once", async () => {
    const s = await account(4);
    const g = await group("G", { keep_last: 1 });
    await members(g.id, { add_profiles: [s.pid], accept_deletions: true });
    const c = (await ok(`${B}/changes`)).changes[0];
    const r = await Promise.all([adm(`${B}/changes/${c.id}/cancel`, "POST", {}), adm(`${B}/changes/${c.id}/cancel`, "POST", {})]);
    expect(r.map((x) => x.status).sort()).toEqual([200, 409]);
    expect(await hold(s.acc)).toBeGreaterThan(Date.now());
  });
  it("two administrators save at once: the second is refused", async () => {
    await account(2);
    await setDef({ keep_last: 9 });
    const h = hooked(6, "after", () => setDef({ keep_last: 8 }));
    const body = await agreed(`${A}/retention`, "PUT", { default: { ...OFF, keep_last: 7, limit_bytes: 20 * GIB }, v: 2, accept_deletions: true });
    const r = await adm(`${A}/retention`, "PUT", body, h.e);
    expect([r.status, ((await r.json()) as any).error]).toEqual([409, "changed_meanwhile"]);
    expect(await q("SELECT keep_last AS n FROM retention_settings").first()).toEqual({ n: 8 });
  });
  it("a merge while a change is being saved: the target waits", async () => {
    const t = await account(1), s = await account(5, "Shop");
    const g = await group("G", { keep_last: 1 });
    const h = hooked(6, "after", () => ok(`${A}/accounts/${t.acc}/merge`, "POST", { source: s.acc }));
    const body = await agreed(`${B}/groups/${g.id}/members`, "POST", { add_profiles: [s.pid], accept_deletions: true });
    await adm(`${B}/groups/${g.id}/members`, "POST", body, h.e);
    expect(h.ran()).toBe(true);
    expect(await hold(t.acc)).toBeGreaterThan(Date.now());
    expect(await pruneSnapshots(E, Date.now(), t.acc)).toBe(0);
  });
  it("a base a computer reported outlives a group of 1, until the computer is revoked", async () => {
    const s = await account(5);
    const r = await call("/api/bases", { method: "PUT", token: s.dev.access, json: { bases: [{ profile_id: s.pid, layer: "common", snapshot_id: s.snaps[1] }] } });
    console.log("bases", r.status, await r.text());
    await q("INSERT OR REPLACE INTO device_bases (device_id, profile_id, layer, snapshot_id, reported_at) VALUES (?1, ?2, 'common', ?3, 1)", s.dev.deviceId, s.pid, s.snaps[1]).run().catch((e) => console.log(String(e)));
    const g = await group("G", { keep_last: 1 });
    await members(g.id, { add_profiles: [s.pid], accept_deletions: true });
    await pass(2 * DAY);
    await pruneSnapshots(E, Date.now(), s.acc);
    const left = (await q("SELECT id FROM snapshots WHERE profile_id = ?1 ORDER BY id", s.pid).all<{ id: string }>()).results.map((x) => x.id);
    expect(left).toContain(s.snaps[1]);
    expect(left).toContain(s.snaps[4]);
  });
});
describe("300 accounts and 900 profiles", () => {
  it("add, change, delete, preview, cancel: within the limits", async () => {
    const accs = Array.from({ length: 300 }, () => ulid()), profs = Array.from({ length: 900 }, () => ulid());
    const J = JSON.stringify;
    await q("INSERT INTO accounts (id, name, created_at) SELECT value, 'n' || key, 1 FROM json_each(?1)", J(accs)).run();
    await q("INSERT INTO profiles (id, name, account_id, created_at) SELECT value, 'p' || key, (SELECT value FROM json_each(?2) a WHERE a.key = j.key / 3), 1 FROM json_each(?1) j", J(profs), J(accs)).run();
    const g = await group("Big", { keep_last: 5 }, GIB), h = await group("Other", { keep_last: 2 });
    const t: Record<string, number> = {};
    const time = async (n: string, f: () => Promise<any>) => { const a = Date.now(); const r = await f(); t[n] = Date.now() - a; return r; };
    await time("add accounts", async () => { for (let i = 0; i < 300; i += 200) await members(g.id, { add_accounts: accs.slice(i, i + 200), clear_own: true, accept_deletions: true }); });
    await time("add profiles", async () => { for (let i = 0; i < 900; i += 200) await members(g.id, { add_profiles: profs.slice(i, i + 200), accept_deletions: true }); });
    expect((await adm(`${B}/groups/${g.id}/members`, "POST", { add_accounts: accs.slice(0, 101).concat(profs.slice(0, 100)) })).status).toBe(400);
    const ov = Object.fromEntries(accs.map((a) => [a, { ...OFF, keep_last: 3, limit_bytes: 5 * GIB }]));
    await time("300 own values", () => ok(`${A}/retention`, "PUT", { default: { ...OFF, keep_last: 3, limit_bytes: GIB }, overrides: ov, v: 2, accept_deletions: true }));
    const d = await time("delete group", () => ok(`${B}/groups/${g.id}`, "DELETE", { accounts: "default", profiles: h.id, accept_deletions: true }));
    expect(d.affected).toBeGreaterThanOrEqual(300);
    console.log("entries bytes", (await q("SELECT MAX(length(entries)) AS n FROM backup_changes").first<{ n: number }>())!.n);
    expect(await q("SELECT COUNT(*) AS n FROM backup_group_profiles WHERE group_id = ?1", h.id).first()).toEqual({ n: 900 });
    // taking it back deletes more than the default does now: asked like any change (too many accounts to count)
    await time("cancel", () => ok(`${B}/changes/${d.change_id}/cancel`, "POST", { accept_deletions: true }));
    expect(await q("SELECT COUNT(*) AS n FROM backup_group_profiles WHERE group_id = ?1", g.id).first()).toEqual({ n: 900 });
    expect(await q("SELECT COUNT(*) AS n FROM accounts WHERE backup_group_id = ?1", g.id).first()).toEqual({ n: 300 });
    await time("preview all", () => ok(`${B}/preview`, "POST", { change: { kind: "delete_group", id: g.id, accounts: "default" } }));
    await time("old preview", () => ok(`${A}/retention/preview`, "POST", { default: { ...OFF, keep_last: 3, limit_bytes: GIB } }));
    await time("list profiles", () => ok(`${B}/profiles?limit=200`));
    await time("nightly run", () => runCron(E, Date.now()));
    console.log("ms", J(t));
  }, 120_000);
});
