// The rules from before go on while a change waits (DESIGN section 97), several changes at once, what is confirmed, and
// the mark for older Workers.
import { beforeEach, describe, expect, it } from "vitest";
import { foldAndDelete } from "../../src/fold";
import { pruneSnapshots } from "../../src/prune";
import { runCron } from "../../src/gc";
import { A, B, DAY, E, GIB, HOUR, OFF, account, adm, count, group, hold, hooked, members, ok, pass, q, reset, setDef } from "./backupreview_lib";
import { jsonOf } from "./helpers";

beforeEach(reset);

const prune = (acc: string) => pruneSnapshots(E, Date.now(), acc);
const changes = async () => (await ok(`${B}/changes`)).changes as any[];
const mark = async () => (await q("SELECT value FROM server_settings WHERE key = 'prune_rules'").first<{ value: string }>())?.value ?? null;

/** Six versions, and a default that keeps all of them, saved long enough ago. */
async function settled(n = 6) {
  const s = await account(n);
  await setDef({ keep_last: 10 });
  await pass(2 * DAY);
  return s;
}

describe("the rules from before go on", () => {
  it("several changes wait at once: only what every one of them allows goes", async () => {
    const s = await settled();
    await setDef({ keep_last: 4 });
    await pass(12 * HOUR);
    await setDef({ keep_last: 2 });
    // 10 (first change) still holds everything
    expect(await prune(s.acc)).toBe(0);
    await pass(13 * HOUR); // the first is over, the second still waits: 4 rules
    expect(await prune(s.acc)).toBe(2);
    expect(await count(s.pid)).toBe(4);
    await pass(12 * HOUR);
    expect(await prune(s.acc)).toBe(2);
    expect(await count(s.pid)).toBe(2);
  });

  it("an old rule that cannot be read: nothing is deleted", async () => {
    for (const old of ["junk", "", '{"a":{},"p":[]}', null]) {
      await reset();
      const s = await settled();
      await setDef({ keep_last: 9 });
      await pass(2 * DAY);
      await setDef({ keep_last: 8 });
      await q("UPDATE backup_changes SET old = ?1 WHERE until > ?2", old ?? '{"a":{"*":{"l":1,"r":[1]}},"p":{}}', Date.now()).run();
      await q("UPDATE retention_settings SET keep_last = 1").run();
      const bad = await prune(s.acc);
      if (old !== null) expect(bad, String(old)).toBe(0);
    }
  });

  it("a part of an old rule that makes no sense: nothing of the account is deleted", async () => {
    const s = await settled();
    await setDef({ keep_last: 2 });
    await q("UPDATE backup_changes SET old = json_set(old, ?1, json('{\"l\":null,\"r\":[1]}')) WHERE until > ?2", `$.a."${s.acc}"`, Date.now()).run();
    expect(await prune(s.acc)).toBe(0);
  });

  it("'clean up now' cleans by the old rule and says until when", async () => {
    const s = await settled();
    await setDef({ keep_last: 4 });
    await pass(2 * DAY);
    await setDef({ keep_last: 1 });
    const r = await ok(`${A}/accounts/${s.acc}/cleanup`, "POST", {});
    expect(r).toMatchObject({ snapshots_removed: 2, held_by_wait: 3 });
    expect(r.waiting_until).toBeGreaterThan(Date.now());
    expect(await count(s.pid)).toBe(4);
  });

  it("nothing is deleted once something was saved after the plan was made", async () => {
    const s = await settled();
    await setDef({ keep_last: 1 });
    await pass(2 * DAY);
    // one account's load is eleven statements; the looser default is saved right after it
    const h = hooked(11, "after", () => setDef({ keep_last: 20 }));
    expect(await pruneSnapshots(h.e as any, Date.now(), s.acc)).toBe(0);
    expect(h.ran()).toBe(true);
    expect(await count(s.pid)).toBe(6);
    await expect(foldAndDelete(E, [s.snaps[0]!], "no such number")).rejects.toMatchObject({ code: "conflict_retry" });
    expect(await count(s.pid)).toBe(6);
  });
});

describe("what is confirmed is what was shown", () => {
  it("a yes without the numbers, with numbers of before another change, or with fewer than would go now, asks again", async () => {
    const s = await settled();
    const g = await group("G", { keep_last: 3 });
    const post = (extra: object) => adm(`${B}/groups/${g.id}/members`, "POST", { add_accounts: [s.acc], accept_deletions: true, ...extra });
    let r = await post({});
    const first = await jsonOf(r);
    expect([r.status, first.error, first.versions]).toEqual([409, "would_delete", 3]);
    const pv = await ok(`${B}/preview`, "POST", { change: { kind: "members", id: g.id, add_accounts: [s.acc] } });
    expect([pv.versions, pv.confirm]).toEqual([3, first.confirm]);
    // one version more than was shown
    const [rev] = first.confirm.split(".");
    r = await post({ confirm: `${rev}.2` });
    expect([r.status, (await jsonOf(r)).versions]).toEqual([409, 3]);
    await setDef({ keep_last: 9 }); // another change: the number of the last change moved on
    r = await post({ confirm: first.confirm });
    const again = await jsonOf(r);
    expect(r.status).toBe(409);
    expect((await post({ confirm: again.confirm })).status).toBe(200);
    expect(await count(s.pid)).toBe(6);
  });

  it("a smaller limit of one account is asked for, listed and can be taken back", async () => {
    const s = await settled(3);
    const url = `${A}/accounts/${s.acc}/quota`;
    const r = await adm(url, "PUT", { quota_bytes: GIB, v: 2 });
    const b = await jsonOf(r);
    expect([r.status, b.error]).toEqual([409, "would_delete"]);
    const saved = await ok(url, "PUT", { quota_bytes: GIB, v: 2, accept_deletions: true, confirm: b.confirm });
    expect(saved.hold_until).toBeGreaterThan(Date.now());
    expect((await changes())[0]).toMatchObject({ id: saved.change_id, action: "account.quota", can_cancel: true });
    await ok(`${B}/changes/${saved.change_id}/cancel`, "POST", {});
    expect(await q("SELECT quota_bytes FROM accounts WHERE id = ?1", s.acc).first()).toEqual({ quota_bytes: null });
  });
});

describe("taking back is a change like any other", () => {
  it("one that deletes more is asked for, waits and is listed, and cannot be cancelled in turn", async () => {
    const s = await settled();
    const g = await group("G", { keep_last: 2 });
    await members(g.id, { add_accounts: [s.acc], accept_deletions: true });
    await pass(HOUR);
    const [first] = await changes();
    // the default gets small while the account is in the group
    await setDef({ keep_last: 1 });
    const r = await adm(`${B}/changes/${first.id}/cancel`, "POST", {});
    const b = await jsonOf(r);
    expect([r.status, b.error]).toEqual([409, "would_delete"]);
    const done = await ok(`${B}/changes/${first.id}/cancel`, "POST", { accept_deletions: true, confirm: b.confirm });
    expect(done.hold_until).toBeGreaterThan(Date.now());
    expect((await changes()).find((c) => c.id === done.change_id)).toMatchObject({ action: "backup.cancel", cancellation: true, deletes: true, can_cancel: false, groups: [g.id] });
    expect(await prune(s.acc)).toBe(0);
    const back = await adm(`${B}/changes/${done.change_id}/cancel`, "POST", { accept_deletions: true });
    expect([back.status, (await jsonOf(back)).error]).toEqual([409, "is_cancellation"]);
    expect(await q("SELECT backup_group_id AS g FROM accounts WHERE id = ?1", s.acc).first()).toEqual({ g: null });
  });

  it("after cancelling once no listed change can bring the deletion back", async () => {
    const s = await settled();
    const g = await group("Shop floor", { keep_last: 2 });
    await members(g.id, { add_profiles: [s.pid], accept_deletions: true });
    const [first] = await changes();
    expect(first).toMatchObject({ can_cancel: true, cancellation: false, added_profiles: 1, removed_profiles: 0, groups: [g.id], account_id: null });
    const done = await ok(`${B}/changes/${first.id}/cancel`, "POST", {});
    const left = await changes();
    expect(left.filter((c) => c.can_cancel)).toEqual([]);
    for (const c of left) expect(c).toMatchObject({ id: done.change_id, cancellation: true, deletes: false });
    expect(await q("SELECT COUNT(*) AS n FROM backup_group_profiles").first()).toEqual({ n: 0 });
  });

  it("a group deleted with 'keep values' since: the accounts get the old values", async () => {
    const s = await settled();
    const g = await group("G", { keep_last: 8 });
    await members(g.id, { add_accounts: [s.acc], accept_deletions: true });
    await pass(2 * DAY);
    const cur = await ok(`${B}/groups/${g.id}`);
    await ok(`${B}/groups/${g.id}`, "PUT", { name: cur.name, rules: { ...OFF, keep_last: 2 }, limit_bytes: null, version: cur.version, accept_deletions: true });
    const [change] = await changes();
    await ok(`${B}/groups/${g.id}`, "DELETE", {});
    await ok(`${B}/changes/${change.id}/cancel`, "POST", {});
    expect(await q("SELECT keep_last AS n FROM account_retention WHERE account_id = ?1", s.acc).first()).toEqual({ n: 8 });
  });

  it("joining a group that was deleted with 'keep values' since: the account is as before", async () => {
    const s = await settled();
    const g = await group("G", { keep_last: 2 });
    await members(g.id, { add_accounts: [s.acc], accept_deletions: true });
    const [change] = await changes();
    await ok(`${B}/groups/${g.id}`, "DELETE", {});
    await ok(`${B}/changes/${change.id}/cancel`, "POST", {});
    expect(await q("SELECT COUNT(*) AS n FROM account_retention WHERE account_id = ?1", s.acc).first()).toEqual({ n: 0 });
    expect(await q("SELECT backup_group_id AS g FROM accounts WHERE id = ?1", s.acc).first()).toEqual({ g: null });
  });
});

describe("merging accounts", () => {
  it("is asked for, waits by the old rules, is listed and cannot be taken back; the group can be kept", async () => {
    const t = await account(1);
    const s = await account(6, "Shop");
    await setDef({ keep_last: 2 });
    const g = await group("Archive", {});
    await members(g.id, { add_accounts: [s.acc] });
    await pass(2 * DAY);
    const merge = (extra: object) => adm(`${A}/accounts/${t.acc}/merge`, "POST", { source: s.acc, v: 2, ...extra });
    const r = await merge({});
    const b = await jsonOf(r);
    expect([r.status, b.error, b.versions]).toEqual([409, "would_delete", 4]);
    const done = await jsonOf(await merge({ accept_deletions: true, confirm: b.confirm }));
    expect(done.hold_until).toBeGreaterThan(Date.now());
    const [c] = await changes();
    expect(c).toMatchObject({ id: done.change_id, action: "account.merge", can_cancel: false });
    expect(await jsonOf(await adm(`${B}/changes/${c.id}/cancel`, "POST", {}))).toMatchObject({ error: "cannot_cancel" });
    expect(await prune(t.acc)).toBe(0);
    await pass(2 * DAY);
    expect(await prune(t.acc)).toBe(4);
  });

  it("with keep_group the moved profiles stay in the source's group", async () => {
    const t = await account(1);
    const s = await account(6, "Shop");
    await setDef({ keep_last: 2 });
    const g = await group("Archive", {});
    await members(g.id, { add_accounts: [s.acc] });
    await pass(2 * DAY);
    await ok(`${A}/accounts/${t.acc}/merge`, "POST", { source: s.acc, v: 2, keep_group: true });
    await pass(2 * DAY);
    expect(await prune(t.acc)).toBe(0);
    expect(await q("SELECT group_id FROM backup_group_profiles WHERE profile_id = ?1", s.pid).first()).toEqual({ group_id: g.id });
  });
});

describe("weekly together with monthly rules", () => {
  it("a change that deletes nothing now still waits, without asking", async () => {
    const s = await account(2);
    await setDef({ keep_monthly: 4 });
    await pass(2 * DAY);
    const saved = await ok(`${A}/retention`, "PUT", { default: { ...OFF, keep_weekly: 6, keep_monthly: 8, limit_bytes: 20 * GIB }, v: 2 });
    expect(saved.hold_until).toBeGreaterThan(Date.now());
    expect(await hold(s.acc)).toBeGreaterThan(Date.now());
  });
});

describe("the mark for older Workers", () => {
  it("is written with the first group, membership or waiting change, and a higher one stops this Worker too", async () => {
    await q("DELETE FROM server_settings WHERE key = 'prune_rules'").run();
    const s = await account(4);
    await setDef({ keep_last: 50 }); // waits
    expect(await mark()).toBe("2");
    await q("DELETE FROM server_settings WHERE key = 'prune_rules'").run();
    await pass(2 * DAY);
    await group("G", { keep_last: 1 });
    expect(await mark()).toBe("2");
    await setDef({ keep_last: 1 });
    await pass(2 * DAY);
    for (const value of ["3", "x"]) {
      await q("UPDATE server_settings SET value = ?1 WHERE key = 'prune_rules'", value).run();
      await runCron(E, Date.now());
      expect(await prune(s.acc)).toBe(0);
      const r = await adm(`${A}/accounts/${s.acc}/cleanup`, "POST", {});
      expect([r.status, (await jsonOf(r)).error.code]).toEqual([409, "newer_rules"]);
      await setDef({ keep_last: 2 }); // saving does not take the mark back
      expect(await mark()).toBe(value);
      await pass(2 * DAY);
    }
    expect(await count(s.pid)).toBe(4);
  });
});
