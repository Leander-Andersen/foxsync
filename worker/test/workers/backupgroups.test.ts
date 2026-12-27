// Backup groups (DESIGN section 97) through the routes and the nightly run: who wins, the refusal and the day's wait,
// preview against prune, taking changes back, and removals.
import { env } from "cloudflare:workers";
import { beforeEach, describe, expect, it } from "vitest";
import { runCron } from "../../src/gc";
import { claimProfile } from "../../src/purge";
import { beginStartOver } from "../../src/startover";
import { planOne, planned, loadData, pruneSnapshots } from "../../src/prune";
import { loadSettings } from "../../src/retentionConfig";
import { ADMIN, call, enrollDevice, ensureAccount, freshEmail, jsonOf, newProfile, putBlob, type Dev } from "./helpers";

const DAY = 86_400_000;
const GIB = 1024 ** 3;
const A = "/app/api/admin";
const B = `${A}/backup`;
const OFF = { keep_last: 0, keep_hourly: 0, keep_daily: 0, keep_weekly: 0, keep_monthly: 0, keep_yearly: 0 };
const q = (sql: string, ...v: unknown[]) => env.DB.prepare(sql).bind(...v);
const adm = (path: string, method = "GET", json?: unknown) => call(path, { method, as: ADMIN, json });
/** As a page does it: a refusal with numbers is answered by sending its `confirm` back, when accept_deletions says so. */
const send = async (path: string, method: string, json?: any) => {
  const r = await adm(path, method, json);
  if (r.status !== 409 || !json?.accept_deletions || json.confirm) return r;
  const b = await jsonOf(r.clone());
  return b.error === "would_delete" ? adm(path, method, { ...json, confirm: b.confirm }) : r;
};
const ok = async (path: string, method = "GET", json?: unknown, status = 200) => {
  const r = await send(path, method, json);
  const body = await jsonOf(r);
  expect(r.status, `${method} ${path} ${JSON.stringify(body)}`).toBe(status);
  return body;
};
const no = async (status: number, code: string, path: string, method = "GET", json?: unknown) => {
  const r = await adm(path, method, json);
  const body = await jsonOf(r);
  expect([r.status, body.error], `${method} ${path}`).toEqual([status, code]);
  return body;
};

async function commit(d: Dev, pid: string, base: string | null) {
  const manifest = await putBlob(d, new Uint8Array(64));
  const r = await call(`/api/profiles/${pid}/layers/common/commits`, {
    method: "POST",
    token: d.access,
    json: { base, manifest_blob: manifest, size: 1, blobs: [await putBlob(d, new Uint8Array(1000)), manifest] },
  });
  expect(r.status).toBe(201);
  return (await jsonOf(r)).id as string;
}

async function history(dev: Dev, n: number, name: string) {
  const pid = await newProfile(dev, name);
  const snaps: string[] = [];
  let base: string | null = null;
  for (let i = 0; i < n; i++) snaps.push((base = await commit(dev, pid, base)));
  const now = Date.now();
  for (let i = 0; i < n; i++) await q("UPDATE snapshots SET created_at = ?1 WHERE id = ?2", now - (n - i) * 7 * DAY, snaps[i]).run();
  return { pid, snaps };
}

/** An account with one profile of `n` weekly versions. */
async function account(n = 6, name = "Work") {
  const email = freshEmail("grp");
  const dev = await enrollDevice("d", email);
  const acc = await ensureAccount(email);
  return { email, dev, acc, ...(await history(dev, n, name)) };
}

const count = async (pid: string) => (await q("SELECT COUNT(*) AS n FROM snapshots WHERE profile_id = ?1", pid).first<{ n: number }>())!.n;
const ids = async (pid: string) => (await q("SELECT id FROM snapshots WHERE profile_id = ?1 ORDER BY id", pid).all<{ id: string }>()).results.map((r) => r.id);
const hold = async (acc: string) => (await q("SELECT prune_hold_until AS t FROM accounts WHERE id = ?1", acc).first<{ t: number | null }>())!.t;
/** A day later: every wait is over. */
const nextDay = () => env.DB.batch([q("UPDATE accounts SET prune_hold_until = NULL"), q("UPDATE backup_changes SET until = 1")]);
const group = async (name: string, rules: Partial<typeof OFF>, limit: number | null = null) =>
  (await ok(`${B}/groups`, "POST", { name, rules: { ...OFF, ...rules }, limit_bytes: limit }, 201)) as { id: string; version: number };
const addProfile = (gid: string, pid: string, accept = true) => send(`${B}/groups/${gid}/members`, "POST", { add_profiles: [pid], accept_deletions: accept });
let n = 0;
const uniq = (s: string) => `${s} ${++n}`;

beforeEach(async () => {
  await env.DB.batch([
    q("DELETE FROM retention_settings"),
    q("DELETE FROM account_retention"),
    q("DELETE FROM backup_group_profiles"),
    q("DELETE FROM backup_groups"),
    q("DELETE FROM backup_changes"),
    q("UPDATE accounts SET backup_group_id = NULL, quota_bytes = NULL, prune_hold_until = NULL"),
    q("DELETE FROM server_settings WHERE key IN ('prune_cursor', 'prune_rules')"),
  ]);
});

describe("a change that deletes more", () => {
  it("is refused without accept_deletions, waits a day, and only then deletes what the preview counted", async () => {
    const s = await account(6);
    const g = await group(uniq("Small"), { keep_last: 2 });
    const change = { kind: "members", id: g.id, add_profiles: [s.pid] };

    const first = await ok(`${B}/preview`, "POST", { change });
    expect(first).toMatchObject({ affected: [s.acc], tightens: true });
    const pv = await ok(`${B}/preview`, "POST", { change, accounts: [s.acc] });
    expect(pv.accounts).toEqual([expect.objectContaining({ id: s.acc, versions: 4, new_versions: 4, new_profiles: 1 })]);
    expect(pv.accounts[0].new_bytes).toBeGreaterThan(4000);

    const refused = await no(409, "would_delete", `${B}/groups/${g.id}/members`, "POST", { add_profiles: [s.pid] });
    expect(refused).toMatchObject({ accounts: 1, reason: "lower" });
    expect(await q("SELECT 1 AS x FROM backup_group_profiles").first()).toBeNull();

    const before = await ids(s.pid);
    const saved = await ok(`${B}/groups/${g.id}/members`, "POST", { add_profiles: [s.pid], accept_deletions: true });
    expect(saved.hold_until).toBeGreaterThan(Date.now() + DAY - 60_000);
    await runCron(env as any, Date.now());
    expect(await count(s.pid)).toBe(6);

    // what the plan says is what goes, one by one
    const { settings } = await loadSettings(env as any, s.acc);
    const plan = planned(planOne(await loadData(env as any, s.acc), settings, s.acc, false));
    expect(plan).toHaveLength(4);
    await runCron(env as any, saved.hold_until + 1000);
    expect(await ids(s.pid)).toEqual(before.filter((x) => !plan.includes(x)).sort());
  });

  it("can be taken back within the day, and then nothing is lost", async () => {
    const s = await account(6);
    const g = await group(uniq("Small"), { keep_last: 1 });
    expect((await addProfile(g.id, s.pid)).status).toBe(200);
    const { changes } = await ok(`${B}/changes`);
    expect(changes).toHaveLength(1);
    expect(changes[0]).toMatchObject({ actor: ADMIN, action: "backup.group.members", accounts: 1 });
    await ok(`${B}/changes/${changes[0].id}/cancel`, "POST", {});
    await no(409, "already_cancelled", `${B}/changes/${changes[0].id}/cancel`, "POST", {});
    expect(await q("SELECT 1 AS x FROM backup_group_profiles").first()).toBeNull();
    await nextDay();
    await runCron(env as any, Date.now() + 2 * DAY);
    expect(await count(s.pid)).toBe(6);
  });

  it("cannot be taken back after the day, or over a later change", async () => {
    const s = await account(3);
    const g = await group(uniq("Small"), { keep_last: 1 });
    const h = await group(uniq("Other"), { keep_last: 2 });
    await addProfile(g.id, s.pid);
    const [first] = (await ok(`${B}/changes`)).changes;
    await addProfile(h.id, s.pid);
    await no(409, "changed_meanwhile", `${B}/changes/${first.id}/cancel`, "POST", {});
    await q("UPDATE backup_changes SET until = 1").run();
    await no(409, "too_late", `${B}/changes/${first.id}/cancel`, "POST", {});
    await no(404, "change_not_found", `${B}/changes/01ARZ3NDEKTSV4RRFFQ69G5FAV/cancel`, "POST", {});
  });

  it("changing the default, a group and deleting a group all count", async () => {
    const s = await account(6);
    const save = (d: Record<string, number>, extra = {}) => send(`${A}/retention`, "PUT", { default: { ...OFF, ...d, limit_bytes: GIB }, ...extra });
    // a page from before 0.13 cannot ask: saved, but it waits
    expect((await save({ keep_last: 5 })).status).toBe(200);
    expect(await hold(s.acc)).toBeGreaterThan(Date.now());
    await nextDay();
    expect((await save({ keep_last: 3 }, { v: 2 })).status).toBe(409);
    expect((await save({ keep_last: 3 }, { v: 2, accept_deletions: true })).status).toBe(200);
    expect(await hold(s.acc)).toBeGreaterThan(Date.now());
    // versions of no account wait too
    expect(await q("SELECT 1 AS x FROM backup_changes WHERE json_type(old, '$.a.\"-\"') IS NOT NULL").first()).not.toBeNull();

    const g = await group(uniq("G"), { keep_last: 10 });
    await ok(`${B}/groups/${g.id}/members`, "POST", { add_accounts: [s.acc] });
    await nextDay();
    const cur = await ok(`${B}/groups/${g.id}`);
    const body = { name: cur.name, rules: { ...OFF, keep_last: 2 }, limit_bytes: null, version: cur.version };
    await no(409, "would_delete", `${B}/groups/${g.id}`, "PUT", body);
    await no(409, "changed_meanwhile", `${B}/groups/${g.id}`, "PUT", { ...body, version: cur.version - 1, accept_deletions: true });
    await ok(`${B}/groups/${g.id}`, "PUT", { ...body, accept_deletions: true });
    expect(await hold(s.acc)).toBeGreaterThan(Date.now());
    await nextDay();
    // loosened first, so that going back to the default (3) is the tighter one
    const now = await ok(`${B}/groups/${g.id}`);
    await ok(`${B}/groups/${g.id}`, "PUT", { ...body, rules: { ...OFF, keep_last: 50 }, version: now.version });
    await no(409, "would_delete", `${B}/groups/${g.id}`, "DELETE", { accounts: "default" });
  });

  it("deleting a group with 'keep values' leaves every plan as it was", async () => {
    const s = await account(8);
    const second = await history(s.dev, 5, "Second");
    const g = await group(uniq("Keep"), { keep_last: 3 }, 5 * GIB);
    const h = await group(uniq("Two"), { keep_last: 2 });
    await ok(`${B}/groups/${g.id}/members`, "POST", { add_accounts: [s.acc], accept_deletions: true });
    await ok(`${B}/groups/${g.id}/members`, "POST", { add_profiles: [second.pid], accept_deletions: true });
    const plan = async () => {
      const { settings } = await loadSettings(env as any, s.acc);
      return planned(planOne(await loadData(env as any, s.acc), settings, s.acc, false)).sort();
    };
    const before = await plan();
    expect(before).toHaveLength(7);
    // the profile moves to a group that keeps less: that alone needs the word
    await no(409, "would_delete", `${B}/groups/${g.id}`, "DELETE", { profiles: h.id });
    await ok(`${B}/groups/${g.id}`, "DELETE", { profiles: h.id, accept_deletions: true });
    expect((await plan()).length).toBe(8);
    const [change] = (await ok(`${B}/changes`)).changes;
    await ok(`${B}/changes/${change.id}/cancel`, "POST", {});
    expect(await plan()).toEqual(before);
    // keep the values: the account gets them as its own, the profile goes back to the account's settings, same numbers
    await nextDay();
    await ok(`${B}/groups/${g.id}`, "DELETE", {});
    expect(await plan()).toEqual(before);
    expect(await hold(s.acc)).toBeNull();
    expect(await q("SELECT quota_bytes FROM accounts WHERE id = ?1", s.acc).first()).toEqual({ quota_bytes: 5 * GIB });
  });

  it("a larger number that would drop another version is asked about too", async () => {
    const s = await account(3);
    const days = ["2026-09-02", "2026-09-30", "2026-10-01"];
    for (let i = 0; i < 3; i++) await q("UPDATE snapshots SET created_at = ?1 WHERE id = ?2", Date.parse(days[i] + "T12:00:00Z"), s.snaps[i]).run();
    const g = await group(uniq("M"), { keep_monthly: 2 });
    await addProfile(g.id, s.pid);
    await nextDay();
    const cur = await ok(`${B}/groups/${g.id}`);
    const body = { name: cur.name, rules: { ...OFF, keep_weekly: 1, keep_monthly: 2 }, limit_bytes: null, version: cur.version };
    expect(await no(409, "would_delete", `${B}/groups/${g.id}`, "PUT", body)).toMatchObject({ reason: "versions" });
  });

  it("'clean up now' goes by the rules from before while a change waits, and says so", async () => {
    const s = await account(4);
    const g = await group(uniq("One"), { keep_last: 1 });
    await addProfile(g.id, s.pid);
    const during = await ok(`${A}/accounts/${s.acc}/cleanup`, "POST", {});
    expect(during).toMatchObject({ snapshots_removed: 0, held_by_wait: 3 });
    expect(during.waiting_until).toBeGreaterThan(Date.now());
    expect(await count(s.pid)).toBe(4);
    await nextDay();
    expect(await ok(`${A}/accounts/${s.acc}/cleanup`, "POST", {})).toMatchObject({ snapshots_removed: 3, held_by_wait: 0, waiting_until: null });
    expect(await count(s.pid)).toBe(1);
  });

  it("a smaller limit of one account waits a day", async () => {
    const s = await account(4);
    await ok(`${A}/accounts/${s.acc}/quota`, "PUT", { quota_bytes: GIB });
    expect(await hold(s.acc)).toBeGreaterThan(Date.now());
    await nextDay();
    await ok(`${A}/accounts/${s.acc}/quota`, "PUT", { quota_bytes: 2 * GIB });
    expect(await hold(s.acc)).toBeNull();
  });

  it("merging moves profiles under the target's settings: they wait a day", async () => {
    const t = await account(1);
    const s = await account(4, "Shop");
    await ok(`${A}/accounts/${t.acc}/merge`, "POST", { source: s.acc });
    expect(await hold(t.acc)).toBeGreaterThan(Date.now());
  });
});

describe("keeping everything when in doubt", () => {
  it("a damaged setting or a missing group prunes nothing", async () => {
    const s = await account(5);
    await q("INSERT INTO retention_settings (id, keep_last, keep_hourly, keep_daily, keep_weekly, keep_monthly, keep_yearly, updated_at) VALUES (1,1,0,0,0,0,0,0)").run();
    for (const damage of [
      q("UPDATE accounts SET backup_group_id = 'gone' WHERE id = ?1", s.acc),
      q("UPDATE accounts SET quota_bytes = 'x' WHERE id = ?1", s.acc),
      q("INSERT INTO backup_group_profiles (profile_id, group_id) VALUES (?1, 'gone')", s.pid),
      q("INSERT OR REPLACE INTO account_retention (account_id, keep_last, updated_at) VALUES (?1, -3, 0)", s.acc),
    ]) {
      await damage.run();
      expect(await pruneSnapshots(env as any, Date.now(), s.acc)).toBe(0);
      await env.DB.batch([
        q("UPDATE accounts SET backup_group_id = NULL, quota_bytes = NULL WHERE id = ?1", s.acc),
        q("DELETE FROM backup_group_profiles"),
        q("DELETE FROM account_retention"),
      ]);
    }
    expect(await pruneSnapshots(env as any, Date.now(), s.acc)).toBe(4);
  });

  it("an account starting over, and a profile being removed, are not pruned", async () => {
    const s = await account(5);
    await q("INSERT INTO retention_settings (id, keep_last, keep_hourly, keep_daily, keep_weekly, keep_monthly, keep_yearly, updated_at) VALUES (1,1,0,0,0,0,0,0)").run();
    await q("INSERT INTO key_resets (account_id, started_at, actor, full) VALUES (?1, 1, 'x', 0)", s.acc).run();
    expect(await pruneSnapshots(env as any, Date.now(), s.acc)).toBe(0);
    await q("DELETE FROM key_resets").run();

    const g = await group(uniq("Gone"), { keep_last: 1 });
    await addProfile(g.id, s.pid);
    await q("UPDATE profiles SET deleted_at = 1 WHERE id = ?1", s.pid).run();
    expect(await claimProfile(env as any, s.pid, ADMIN, Date.now())).toBe(true);
    expect(await q("SELECT 1 AS x FROM backup_group_profiles WHERE profile_id = ?1", s.pid).first()).toBeNull();
    // its rows are still there, without a profile: neither the account's pass nor the one for no account takes them
    await nextDay();
    await q("UPDATE backup_changes SET until = 1").run();
    expect(await pruneSnapshots(env as any, Date.now(), "")).toBe(0);
    expect(await count(s.pid)).toBe(5);
  });

  it("starting over leaves no group row of a removed profile", async () => {
    const s = await account(2);
    const g = await group(uniq("Over"), { keep_last: 1 });
    await addProfile(g.id, s.pid);
    await q("UPDATE devices SET revoked_at = 1 WHERE account_id = ?1", s.acc).run();
    await beginStartOver(env as any, s.acc, s.email, []);
    expect(await q("SELECT 1 AS x FROM backup_group_profiles").first()).toBeNull();
  });

  it("taking back a change does not bring back the row of a removed profile", async () => {
    const s = await account(2);
    const g = await group(uniq("Back"), { keep_last: 1 });
    await addProfile(g.id, s.pid);
    await ok(`${B}/groups/${g.id}/members`, "POST", { remove_profiles: [s.pid] });
    await q("DELETE FROM backup_changes").run();
    await ok(`${B}/groups/${g.id}`, "DELETE", {});
    await q("UPDATE profiles SET deleted_at = 1 WHERE id = ?1", s.pid).run();
    await claimProfile(env as any, s.pid, ADMIN, Date.now());
    for (const c of (await ok(`${B}/changes`)).changes) await adm(`${B}/changes/${c.id}/cancel`, "POST", {});
    expect(await q("SELECT 1 AS x FROM backup_group_profiles").first()).toBeNull();
  });
});

describe("the storage limit of a group", () => {
  it("is what uploads are measured against, one by one and in a bundle, unless the account has its own", async () => {
    const s = await account(1);
    const g = await group(uniq("Tight"), { keep_last: 10 }, 100 * 1024 * 1024);
    await ok(`${B}/groups/${g.id}/members`, "POST", { add_accounts: [s.acc], accept_deletions: true });
    expect((await jsonOf(await call("/api/overview", { token: s.dev.access }))).account.usage.storage_bytes_limit).toBe(100 * 1024 * 1024);
    await q("UPDATE accounts SET used_bytes = ?2 WHERE id = ?1", s.acc, 100 * 1024 * 1024 - 10).run();
    const put = () => call(`/api/blobs/${"ab".repeat(32)}`, { method: "PUT", token: s.dev.access, body: new Uint8Array(1000) });
    expect((await put()).status).toBe(429);
    const bundle = new Uint8Array(36 + 1000);
    bundle.fill(0xcd, 0, 32);
    new DataView(bundle.buffer).setUint32(32, 1000);
    const br = await call("/api/blobs/put", { method: "POST", token: s.dev.access, body: bundle });
    expect([br.status, (await jsonOf(br)).error]).toEqual([429, "quota_exceeded"]);
    await q("UPDATE accounts SET quota_bytes = ?2 WHERE id = ?1", s.acc, GIB).run();
    expect((await put()).status).toBeLessThan(300);
  });
});

describe("lists", () => {
  it("profiles with where their rules come from, searched, filtered and paged", async () => {
    const s = await account(2, "Zebra");
    await history(s.dev, 1, "Alpaca");
    const g = await group(uniq("Lists"), { keep_last: 4 });
    await addProfile(g.id, s.pid);
    const mail = encodeURIComponent(s.email);
    const p1 = await ok(`${B}/profiles?q=${mail}&limit=1`);
    expect(p1).toMatchObject({ total: 2, profiles: [{ name: "Alpaca", source: "builtin", group: null, versions: 1 }] });
    const p2 = await ok(`${B}/profiles?q=${mail}&limit=1&cursor=${p1.next_cursor}`);
    expect(p2.profiles[0].bytes).toBeGreaterThan(2000);
    expect(p2).toMatchObject({ next_cursor: null, profiles: [{ name: "Zebra", source: "profile_group", group: { id: g.id }, versions: 2 }] });
    for (const sort of ["owner", "last"]) expect((await ok(`${B}/profiles?q=${mail}&sort=${sort}&limit=1`)).profiles).toHaveLength(1);
    expect((await ok(`${B}/profiles?q=${mail}&group=${g.id}`)).total).toBe(1);
    expect((await ok(`${B}/profiles?q=${mail}&group=none`)).total).toBe(1);
    expect((await ok(`${B}/profiles?q=${mail}&group=own`)).total).toBe(0);
    const one = await ok(`${B}/profiles/${s.pid}`);
    expect(one).toMatchObject({ rules: { ...OFF, keep_last: 4 }, limit_source: "builtin", account: { emails: [s.email] } });
    expect(one.bytes).toBeGreaterThan(2000);
    expect((await ok(`${B}/groups?q=Lists`)).groups[0]).toMatchObject({ id: g.id, profiles: 1, accounts: 0 });
    expect((await ok(`${B}/groups/${g.id}/members?kind=profile`)).members).toEqual([expect.objectContaining({ id: s.pid, name: "Zebra" })]);
    expect((await ok(`${B}/groups/${g.id}/members`)).total).toBe(0);
    expect((await ok(`${B}/accounts?q=${mail}`)).accounts).toEqual([expect.objectContaining({ id: s.acc })]);
  });
});

describe("who may, and what is taken", () => {
  it("every route refuses a person who is no administrator, on the website and from a computer", async () => {
    const s = await account(1);
    const g = await group(uniq("Closed"), { keep_last: 1 });
    const id = g.id;
    const read = ["groups", `groups/${id}`, `groups/${id}/members`, "accounts", "profiles", `profiles/${s.pid}`, "changes"];
    const write: [string, string][] = [
      ["POST", `groups/${id}/members`],
      ["POST", "preview"],
      ["POST", `changes/${id}/cancel`],
    ];
    const website: [string, string][] = [["POST", "groups"], ["PUT", `groups/${id}`], ["DELETE", `groups/${id}`]];
    for (const [method, path] of [...read.map((p): [string, string] => ["GET", p]), ...write, ...website]) {
      const web = await call(`${B}/${path}`, { method, as: s.email, json: method === "GET" ? undefined : {} });
      expect(web.status, `${method} ${path}`).toBe(403);
      const cli = await call(`/api/admin/backup/${path}`, { method, token: s.dev.access, json: method === "GET" ? undefined : {} });
      // making, changing and deleting groups is on the website only
      expect(cli.status, `cli ${method} ${path}`).toBe(website.some(([m, p]) => m === method && p === path) ? (method === "POST" ? 405 : 405) : 403);
    }
    const admin = await enrollDevice("adm", ADMIN);
    await ensureAccount(ADMIN);
    const post = (extra: object) => call(`/api/admin/backup/groups/${id}/members`, { method: "POST", token: admin.access, json: { add_profiles: [s.pid], accept_deletions: true, ...extra } });
    let r = await post({});
    if (r.status === 409) r = await post({ confirm: (await jsonOf(r)).confirm });
    expect(r.status).toBe(200);
    expect(await q("SELECT actor_email AS a FROM audit_log WHERE action = 'backup.group.members' AND target = ?1", id).first()).toEqual({ a: `device:${ADMIN}` });
  });

  it("refuses hostile input", async () => {
    const s = await account(1);
    const g = await group("Hostile", { keep_last: 1 });
    const rules = { ...OFF, keep_last: 1 };
    await no(409, "name_taken", `${B}/groups`, "POST", { name: "hostile", rules, limit_bytes: null });
    await no(400, "invalid_name", `${B}/groups`, "POST", { name: "x".repeat(61), rules });
    await no(400, "invalid_name", `${B}/groups`, "POST", { name: "a\u0000b", rules });
    await no(400, "invalid_rules", `${B}/groups`, "POST", { name: "r" });
    await no(400, "invalid_keep_daily", `${B}/groups`, "POST", { name: "r", rules: { ...rules, keep_daily: -1 } });
    await no(400, "invalid_keep_last", `${B}/groups`, "POST", { name: "r", rules: { ...rules, keep_last: "1" } });
    await no(400, "invalid_limit_bytes", `${B}/groups`, "POST", { name: "r", rules, limit_bytes: 5 });
    const m = `${B}/groups/${g.id}/members`;
    await no(400, "invalid_ids", m, "POST", {});
    await no(400, "invalid_ids", m, "POST", { add_profiles: "x" });
    await no(400, "invalid_id", m, "POST", { add_profiles: ["' OR 1=1"] });
    await no(400, "invalid_ids", m, "POST", { add_profiles: Array.from({ length: 201 }, () => s.pid) });
    await no(404, "account_not_found", m, "POST", { add_accounts: [s.pid] });
    await no(404, "profile_not_found", m, "POST", { add_profiles: [s.acc] });
    await no(404, "not_a_member", m, "POST", { remove_accounts: [s.acc] });
    await no(404, "group_not_found", `${B}/groups/${s.acc}/members`, "POST", { add_accounts: [s.acc] });
    await no(400, "invalid_change", `${B}/preview`, "POST", { change: { kind: "nope" } });
    await no(400, "too_many_accounts", `${B}/preview`, "POST", { change: { kind: "default" }, accounts: Array.from({ length: 6 }, (_, i) => `01ARZ3NDEKTSV4RRFFQ69G5FA${i}`) });
    await no(400, "invalid_sort", `${B}/profiles?sort=toString`);
    await no(400, "invalid_cursor", `${B}/profiles?cursor=eyJ9`);
    await no(400, "invalid_id", `${B}/profiles?group=x`);
  });
});
