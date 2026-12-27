// Each test says what should hold. Those named F.. fail on 08b3ba1: they are the findings.
import { beforeEach, describe, expect, it } from "vitest";
import { runCron } from "../../src/gc";
import { pruneSnapshots } from "../../src/prune";
import * as old from "../old012/prune";
import { A, B, DAY, E, GIB, HOUR, MIB, OFF, account, adm, agreed, count, group, history, hold, hooked, members, ok, pass, q, reset, setDef } from "./backupreview_lib";
import { jsonOf } from "./helpers";
beforeEach(reset);

describe("taking a change back", () => {
  it("F1a: cancel puts an account under a default that was tightened meanwhile: asked, or a day's wait", async () => {
    const s = await account(6);
    await setDef({ keep_last: 6 });
    const g = await group("G", { keep_last: 5 });
    await members(g.id, { add_accounts: [s.acc], accept_deletions: true }); // C1
    // C2: the default gets much smaller. The account is in the group, so it is not among the affected ones
    const pv = await ok(`${B}/preview`, "POST", { change: { kind: "default", default: { ...OFF, keep_last: 1, limit_bytes: 20 * GIB } } });
    expect(pv.affected).not.toContain(s.acc);
    await setDef({ keep_last: 1 });
    await pass(23 * HOUR);
    const c1 = (await ok(`${B}/changes`)).changes.find((c: any) => c.action === "backup.group.members");
    const r = await adm(`${B}/changes/${c1.id}/cancel`, "POST", {});
    console.log("F1a cancel", r.status, await r.text(), "hold left h", ((await hold(s.acc))! - Date.now()) / HOUR);
    await runCron(E, Date.now() + 2 * HOUR);
    console.log("F1a versions two hours later", await count(s.pid));
    expect(await count(s.pid)).toBeGreaterThanOrEqual(5);
  });
  it("F1b: cancel of a group change hits a member that joined after it, with no wait at all", async () => {
    const s = await account(6);
    await setDef({ keep_last: 1, keep_weekly: 6 });
    await pass(2 * DAY);
    const first = await account(2);
    const g = await group("G", { keep_last: 2, keep_weekly: 1 });
    await members(g.id, { add_accounts: [first.acc], accept_deletions: true });
    const cur = await ok(`${B}/groups/${g.id}`);
    await ok(`${B}/groups/${g.id}`, "PUT", { name: cur.name, rules: { ...OFF, keep_last: 1, keep_weekly: 10 }, limit_bytes: null, version: cur.version, accept_deletions: true });
    await q("UPDATE accounts SET prune_hold_until = NULL WHERE id = ?1", s.acc).run();
    const j = await members(g.id, { add_accounts: [s.acc] }); // keeps more: not asked
    expect(j.hold_until).toBeNull();
    const c = (await ok(`${B}/changes`)).changes.find((x: any) => x.action === "backup.group.update");
    const r = await adm(`${B}/changes/${c.id}/cancel`, "POST", {});
    console.log("F1b cancel", r.status, "hold", await hold(s.acc));
    await runCron(E, Date.now() + 60_000);
    console.log("F1b versions a minute later", await count(s.pid));
    expect(await count(s.pid)).toBe(6);
  });
});

describe("two administrators at once", () => {
  it("F2: 'clean up now' (nothing waits) while another administrator saves a smaller rule: the day is skipped", async () => {
    const s = await account(6);
    await setDef({ keep_last: 10 });
    await reset(); await setDef({ keep_last: 10 }); await pass(2 * DAY);
    let saved: any;
    const h = hooked(11, "before", async () => { saved = await setDef({ keep_last: 1 }); });
    const r = await adm(`${A}/accounts/${s.acc}/cleanup`, "POST", {}, h.e);
    console.log("F2", h.ran(), r.status, await r.text(), "saved says hold", new Date(saved.hold_until).toISOString(), "versions", await count(s.pid));
    expect(h.ran()).toBe(true);
    expect(await count(s.pid)).toBe(6);
  });
  it("F3: an account's own limit removed while the default limit is lowered: nobody is told, no wait", async () => {
    const s = await account(6);
    await setDef({}, 20 * GIB); await pass(2 * DAY);
    await q("UPDATE blobs SET size = ?1 WHERE id IN (SELECT blob_id FROM blob_owners WHERE account_id = ?2) AND size = 1000", 60 * MIB, s.acc).run();
    await q("UPDATE accounts SET used_bytes = ?1, quota_bytes = ?2, prune_hold_until = NULL WHERE id = ?3", 360 * MIB, 10 * GIB, s.acc).run();
    const h = hooked(6, "after", () => ok(`${A}/accounts/${s.acc}/quota`, "PUT", { quota_bytes: null }));
    const body = await agreed(`${A}/retention`, "PUT", { default: { ...OFF, limit_bytes: 100 * MIB }, v: 2, accept_deletions: true });
    const r = await adm(`${A}/retention`, "PUT", body, h.e);
    console.log("F3", h.ran(), r.status, await r.text(), "hold", await hold(s.acc));
    await pruneSnapshots(E, Date.now(), s.acc);
    console.log("F3 versions", await count(s.pid));
    expect(await count(s.pid)).toBe(6);
  });
  it("F4: accept_deletions covers more than the person was shown", async () => {
    const s = await account(6);
    await setDef({ keep_last: 6 }); await pass(2 * DAY);
    const g = await group("G", { keep_last: 5 });
    const change = { kind: "members", id: g.id, add_accounts: [s.acc] };
    const shown = (await ok(`${B}/preview`, "POST", { change, accounts: [s.acc] })).accounts[0].new_versions;
    const { confirm } = await ok(`${B}/preview`, "POST", { change });
    // another administrator; the group is empty, so nobody is asked and nothing is listed
    await ok(`${B}/groups/${g.id}`, "PUT", { name: g.name, rules: { ...OFF, keep_last: 1 }, limit_bytes: null, version: g.version });
    const r = await adm(`${B}/groups/${g.id}/members`, "POST", { add_accounts: [s.acc], accept_deletions: true, confirm });
    const t = await r.text();
    expect([r.status, JSON.parse(t).error]).toEqual([409, "would_delete"]);
    await pass(2 * DAY);
    const gone = await pruneSnapshots(E, Date.now(), s.acc);
    console.log("F4 shown", shown, "answer", r.status, t, "deleted", gone);
    expect(gone).toBeLessThanOrEqual(shown);
  });
});

describe("ways that do not ask", () => {
  it("F5a: merge: the answer or the list of changes says that versions will be deleted", async () => {
    const t = await account(1), s = await account(6, "Shop");
    await setDef({ keep_last: 1 });
    const g = await group("Archive", {});
    await members(g.id, { add_accounts: [s.acc] });
    await pass(2 * DAY);
    const m = await ok(`${A}/accounts/${t.acc}/merge`, "POST", { source: s.acc });
    const { changes } = await ok(`${B}/changes`);
    await pass(2 * DAY);
    const gone = await pruneSnapshots(E, Date.now(), t.acc);
    console.log("F5a", JSON.stringify(m), "changes", changes.filter((c: any) => c.action === "account.merge").length, "deleted", gone);
    expect(gone === 0 || "hold_until" in m || changes.some((c: any) => c.action === "account.merge")).toBe(true);
  });
  it("F5b: a smaller limit of one account: likewise", async () => {
    const s = await account(3);
    const m = await ok(`${A}/accounts/${s.acc}/quota`, "PUT", { quota_bytes: GIB });
    const { changes } = await ok(`${B}/changes`);
    console.log("F5b", JSON.stringify(m), changes.length);
    expect("hold_until" in m || changes.length > 0).toBe(true);
  });
  it("F6: a limit in place of one that could not be read (everything was kept) waits a day", async () => {
    const s = await account(3);
    await q("UPDATE accounts SET quota_bytes = -1 WHERE id = ?1", s.acc).run();
    await ok(`${A}/accounts/${s.acc}/quota`, "PUT", { quota_bytes: 100 * MIB });
    expect(await hold(s.acc)).toBeGreaterThan(Date.now());
  });
});

describe("the preview", () => {
  it("F7: an account that is starting over is not counted as 'deletes nothing'", async () => {
    const s = await account(6);
    await q("INSERT INTO key_resets (account_id, started_at, actor, full) VALUES (?1, 1, 'x', 0)", s.acc).run();
    const change = { kind: "default", default: { ...OFF, keep_last: 1, limit_bytes: 20 * GIB } };
    const [p] = (await ok(`${B}/preview`, "POST", { change, accounts: [s.acc] })).accounts;
    await setDef({ keep_last: 1 }); await q("DELETE FROM key_resets").run(); await pass(2 * DAY);
    const gone = await pruneSnapshots(E, Date.now(), s.acc);
    console.log("F7", JSON.stringify(p), "deleted", gone);
    expect(p.versions === gone || "frozen" in p).toBe(true);
  });
  it("F8: versions of no account, which follow the default, are mentioned", async () => {
    const s = await account(6);
    await q("UPDATE profiles SET account_id = NULL WHERE id = ?1", s.pid).run();
    const p = await ok(`${B}/preview`, "POST", { change: { kind: "default", default: { ...OFF, keep_last: 1, limit_bytes: 20 * GIB } } });
    await setDef({ keep_last: 1 }); await pass(2 * DAY);
    const gone = await pruneSnapshots(E, Date.now(), "");
    console.log("F8", Object.keys(p), "deleted", gone);
    expect(gone === 0 || "orphans" in p).toBe(true);
  });
});

describe("taking back is refused for a reason that has nothing to do with it", () => {
  it("F9a: one row that points at no group, of any account, blocks every cancel", async () => {
    const s = await account(2), z = await account(1);
    const g = await group("G", { keep_last: 1 });
    await members(g.id, { add_accounts: [s.acc], accept_deletions: true });
    await q("UPDATE accounts SET backup_group_id = 'gone' WHERE id = ?1", z.acc).run();
    const c = (await ok(`${B}/changes`)).changes[0];
    expect((await adm(`${B}/changes/${c.id}/cancel`, "POST", {})).status).toBe(200);
  });
  it("F9b: the group is renamed, or deleted with 'keep values' (not asked), while a change waits", async () => {
    const s = await account(3);
    const g = await group("G", { keep_last: 3 });
    await members(g.id, { add_accounts: [s.acc], accept_deletions: true });
    await ok(`${B}/groups/${g.id}`, "PUT", { name: g.name, rules: { ...OFF, keep_last: 1 }, limit_bytes: null, version: g.version, accept_deletions: true });
    const cur = await ok(`${B}/groups/${g.id}`);
    await ok(`${B}/groups/${g.id}`, "PUT", { name: "Renamed " + Math.random(), rules: cur.rules, limit_bytes: null, version: cur.version });
    const c = (await ok(`${B}/changes`)).changes.find((x: any) => x.action === "backup.group.update");
    const r = await adm(`${B}/changes/${c.id}/cancel`, "POST", {});
    expect([r.status, await jsonOf(r)]).toEqual([200, expect.anything()]);
  });
});

describe("rolling back to 0.12 (its own prune.ts from 3dd7d4e)", () => {
  it("F10a: the advice is followed, and a profile whose group keeps more than its account's own values still loses them", async () => {
    const s = await account(6);
    await setDef({ keep_last: 3 });
    await ok(`${A}/retention`, "PUT", { default: { ...OFF, keep_last: 3, limit_bytes: 20 * GIB }, overrides: { [s.acc]: { ...OFF, keep_last: 2 } }, v: 2, accept_deletions: true });
    const g = await group("Loose", { keep_last: 100 });
    await members(g.id, { add_profiles: [s.pid], accept_deletions: true });
    await pass(3 * DAY);
    expect(await pruneSnapshots(E, Date.now(), s.acc)).toBe(0);
    await setDef({ keep_last: 100 }); // the advice of the design note
    const gone = await old.pruneSnapshots(E, Date.now(), s.acc);
    console.log("F10a the old Worker deleted", gone);
    expect(gone).toBe(0);
  });
  it("F10b: the advice is followed, and a change that still waits is carried out in the first night", async () => {
    const s = await account(6);
    await setDef({ keep_last: 10 });
    await ok(`${A}/retention`, "PUT", { default: { ...OFF, keep_last: 10, limit_bytes: 20 * GIB }, overrides: { [s.acc]: { ...OFF, keep_last: 1 } }, v: 2, accept_deletions: true });
    expect(await pruneSnapshots(E, Date.now(), s.acc)).toBe(0);
    const gone = await old.pruneSnapshots(E, Date.now(), s.acc);
    console.log("F10b the old Worker deleted", gone);
    expect(gone).toBe(0);
  });
  it("F10c: without following it: a loose group is ignored", async () => {
    const s = await account(6);
    await setDef({ keep_last: 1 });
    const g = await group("Archive", {});
    await members(g.id, { add_accounts: [s.acc] });
    await pass(2 * DAY);
    expect(await pruneSnapshots(E, Date.now(), s.acc)).toBe(0);
    const gone = await old.pruneSnapshots(E, Date.now(), s.acc);
    console.log("F10c the old Worker deleted", gone);
    expect(gone).toBe(0);
  });
});
