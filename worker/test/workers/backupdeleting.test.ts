// DESIGN sections 95 and 97: an account that is being deleted is none of the backup settings' business, and rights
// taken away while a change is on its way save nothing.
import { beforeEach, describe, expect, it } from "vitest";
import { pruneSnapshots } from "../../src/prune";
import { A, B, E, account, adm, count, group, hooked, members, ok, q, reset } from "./backupreview_lib";
import { call, ensureAccount, freshEmail, jsonOf } from "./helpers";

beforeEach(async () => {
  await reset();
});

describe("an account being deleted", () => {
  it("is left out of lists, previews, groups and pruning, and takes no change", async () => {
    const goes = await account(4, "Gone");
    const g = await group("Keeps one", { keep_last: 1 });
    await members(g.id, { add_accounts: [goes.acc], accept_deletions: true });
    await q("UPDATE backup_changes SET until = 0").run();
    await q("UPDATE accounts SET prune_hold_until = NULL, deleting_at = 1 WHERE id = ?1", goes.acc).run();

    expect((await ok(`${B}/groups/${g.id}`)).accounts).toBe(0);
    expect((await ok(`${B}/groups/${g.id}/members`)).members).toEqual([]);
    for (const list of ["accounts", "profiles"]) expect(JSON.stringify(await ok(`${B}/${list}`))).not.toContain(goes.acc);
    expect((await adm(`${B}/profiles/${goes.pid}`)).status).toBe(404);
    const change = { kind: "group", id: g.id, name: g.name, rules: { keep_last: 2, keep_hourly: 0, keep_daily: 0, keep_weekly: 0, keep_monthly: 0, keep_yearly: 0 }, limit_bytes: null };
    expect((await ok(`${B}/preview`, "POST", { change })).affected).not.toContain(goes.acc);
    const counted = await ok(`${B}/preview`, "POST", { change, accounts: [goes.acc] });
    expect(counted.accounts[0]).toMatchObject({ versions: 0, new_versions: 0 });

    for (const [path, method, body] of [
      [`${B}/groups/${g.id}/members`, "POST", { add_accounts: [goes.acc] }],
      [`${A}/accounts/${goes.acc}/quota`, "PUT", { quota_bytes: null, v: 2 }],
    ] as const) {
      const r = await adm(path, method, body);
      expect((await jsonOf(r)).error).toBe("account_deleting");
    }
    await pruneSnapshots(E, Date.now(), goes.acc);
    expect(await count(goes.pid)).toBe(4);
  });
});

describe("an administrator whose rights go while a change is on its way", () => {
  it("saves nothing", async () => {
    const other = freshEmail("admin");
    await ensureAccount(other);
    await q("INSERT INTO admins (email, added_by, added_at) VALUES (?1, 'x@example.org', 1)", other).run();
    // the batch that reads the settings is the first of six statements
    const { e } = hooked(6, "after", () => q("DELETE FROM admins WHERE email = ?1", other).run());
    const r = await call(`${B}/groups`, { method: "POST", as: other, json: { name: "Late", rules: { keep_last: 1, keep_hourly: 0, keep_daily: 0, keep_weekly: 0, keep_monthly: 0, keep_yearly: 0 }, limit_bytes: null } }, e as any);
    expect(r.status).toBe(403);
    expect((await q("SELECT COUNT(*) AS n FROM backup_groups").first<{ n: number }>())!.n).toBe(0);
  });
});
