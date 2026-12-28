import { env } from "cloudflare:workers";
import { describe, expect, it } from "vitest";
import { runCron } from "../../src/gc";
import { pruneAudit, pruneComputers } from "../../src/retire";
import { ulid } from "../../src/util";
import { count, naming, q, run, whole } from "./account-delete-util";
import { ADMIN, call, enrollDevice, freshEmail, jsonOf, newProfile, withVars } from "./helpers";

// Design section 117: audit lines after 12 months, removed computers after 90 days, deleting one's own account.

const DAY = 24 * 3600_000;
const E = () => env as unknown as Env;
const accountOf = async (email: string) => (await q("SELECT account_id AS a FROM identities WHERE email = ?1", email).first<{ a: string }>())!.a;
const line = (at: number, actor: string, action: string, target: string | null, detail: object | null = null) =>
  run("INSERT INTO audit_log (id, at, actor_email, action, target, detail) VALUES (?1, ?2, ?3, ?4, ?5, ?6)", ulid(at), at, actor, action, target, detail && JSON.stringify(detail));
const allow = (allowed: boolean) => call("/app/api/admin/self-delete", { method: "PUT", as: ADMIN, json: { allowed } });
const erase = (as: string, confirm: string, e?: Env) => call("/app/api/account/delete", { method: "POST", as, json: { confirm } }, e as never);
const jobOf = async (r: Response) => (await jsonOf(r)).deletion_id as string;

describe("the audit log after 12 months", () => {
  it("goes in batches, oldest first, and can be stopped between them", async () => {
    const now = Date.now();
    for (let i = 0; i < 5; i++) await line(now - 366 * DAY - i, "server", "test.old", "x" + i);
    await line(now - 364 * DAY, "server", "test.kept", null);
    const old = () => count("SELECT COUNT(*) AS n FROM audit_log WHERE action = 'test.old'");
    await pruneAudit(E(), now, 2, 1);
    expect(await old()).toBe(3);
    await pruneAudit(E(), now, 2);
    expect(await old()).toBe(0);
    expect(await count("SELECT COUNT(*) AS n FROM audit_log WHERE action = 'test.kept'")).toBe(1);
  });

  it("keeps on the account what a deletion needs from the old lines: earlier addresses, also of merged accounts", async () => {
    const [mine, gone, merged] = [freshEmail("now"), freshEmail("earlier"), freshEmail("merged")];
    await enrollDevice("PC", mine);
    const acc = await accountOf(mine);
    const source = ulid();
    const old = Date.now() - 400 * DAY;
    await line(old, ADMIN, "identity.attach", acc, { email: gone });
    await line(old + 1, ADMIN, "identity.attach", source, { email: merged });
    await line(old + 2, ADMIN, "account.merge", acc, { source });
    // what only an old line said was this person's
    await run("INSERT INTO signup_requests (email, status, created_at) VALUES (?1, 'approved', ?3), (?2, 'approved', ?3)", gone, merged, old);
    await pruneAudit(E(), Date.now(), 1);
    await allow(true);
    const info = await jsonOf(await call("/app/api/account/deletion", { as: mine }));
    expect(info.allowed).toBe(true);
    const r = await erase(mine, mine);
    expect(r.status).toBe(202);
    await whole(await jobOf(r));
    expect(await naming([mine, gone, merged])).toEqual([]);
  });
});

describe("removed computers after 90 days", () => {
  it("go with what hangs on them; versions stay and show a removed computer; a blocked one stays", async () => {
    const me = freshEmail("pcs");
    const [keep, lost, young, blocked] = [await enrollDevice("Keep", me), await enrollDevice("Lost", me), await enrollDevice("Young", me), await enrollDevice("Blocked", me)];
    const pid = await newProfile(lost, "Work");
    const acc = await accountOf(me);
    for (const d of [lost, young, blocked]) expect((await call(`/app/api/devices/${d.deviceId}`, { method: "DELETE", as: me })).status).toBe(200);
    const now = Date.now();
    await run("UPDATE devices SET revoked_at = ?1 WHERE id IN (?2, ?3)", now - 91 * DAY, lost.deviceId, blocked.deviceId);
    await run("UPDATE devices SET revoked_at = ?1 WHERE id = ?2", now - 89 * DAY, young.deviceId);
    await run("INSERT INTO hardware_blocks (id, device_id, account_id, key_id, blocked_by, blocked_at) VALUES (?1, ?2, ?3, 'k', ?4, ?5)", ulid(), blocked.deviceId, acc, ADMIN, now);
    const snap = ulid();
    await run("INSERT INTO snapshots (id, profile_id, layer, device_id, created_at, size, manifest_blob) VALUES (?1, ?2, 'common', ?3, ?4, 1, ?5)", snap, pid, lost.deviceId, now, "a".repeat(64));
    await run("INSERT INTO device_keys (device_id, key_id, wrapped) VALUES (?1, 'k1', 'w')", lost.deviceId);

    expect(await pruneComputers(E(), now, 1)).toBeGreaterThanOrEqual(1);
    const rows = (await q("SELECT id FROM devices WHERE account_id = ?1", acc).all<{ id: string }>()).results.map((r) => r.id);
    expect(rows.sort()).toEqual([keep.deviceId, young.deviceId, blocked.deviceId].sort());
    expect(await count("SELECT COUNT(*) AS n FROM device_keys WHERE device_id = ?1", lost.deviceId)).toBe(0);
    expect(await count("SELECT COUNT(*) AS n FROM snapshots WHERE id = ?1", snap)).toBe(1);
    const page = await jsonOf(await call(`/app/api/profiles/${pid}/layers/common/snapshots`, { as: me }));
    expect(page.snapshots[0].device_name).toBe("a removed computer");
    const log = await jsonOf(await call(`/app/api/admin/audit?account=${acc}&action=device.revoke`, { as: ADMIN }));
    expect(log.entries.map((x: any) => x.target_name)).toContain("a removed computer");
    expect((await call("/app/api/overview", { as: me })).status).toBe(200);
    // the account's deletion still finds its lines
    await allow(true);
    await whole(await jobOf(await erase(me, me)));
    expect(await naming([me])).toEqual([]);
    expect(await count("SELECT COUNT(*) AS n FROM audit_log WHERE target = ?1 OR actor_email = 'device:' || ?1", lost.deviceId)).toBe(0);
  });
});

describe("deleting one's own account", () => {
  it("is off unless switched on, and the server refuses also when called directly", async () => {
    const me = freshEmail("off");
    await enrollDevice("PC", me);
    await run("DELETE FROM server_settings WHERE key = 'self_delete'");
    expect((await jsonOf(await call("/app/api/account/deletion", { as: me }))).allowed).toBe(false);
    const r = await erase(me, me);
    expect(r.status).toBe(403);
    expect((await jsonOf(r)).error).toBe("self_delete_off");
    expect(await (await call("/privacy")).text()).not.toContain("delete your account and its data yourself");
    expect((await call("/app/api/admin/self-delete", { method: "PUT", as: me, json: { allowed: true } })).status).toBe(403);
    await allow(true);
    expect(await (await call("/privacy")).text()).toContain("delete your account and its data yourself");
    expect(await count("SELECT COUNT(*) AS n FROM audit_log WHERE action = 'account.self_delete'")).toBeGreaterThan(0);
  });

  it("is only one's own, only signed in on the website, with the address typed; no address stays", async () => {
    const [me, other] = [freshEmail("self"), freshEmail("other")];
    const dev = await enrollDevice("PC", me);
    await enrollDevice("Theirs", other);
    await allow(true);
    // a computer alone cannot: the website's route wants a sign-in, and computers have none that deletes
    expect((await call("/app/api/account/delete", { method: "POST", token: dev.access, json: { confirm: me } }, withVars({ DEV_BYPASS_ACCESS: "false", ACCESS_AUD: "x" }))).status).toBe(401);
    expect((await call("/api/account/delete", { method: "POST", token: dev.access, json: { confirm: me } })).status).toBe(404);
    expect((await jsonOf(await call("/api/account/deletion", { token: dev.access }))).allowed).toBe(true);
    expect((await erase(me, other)).status).toBe(409);
    const acc = await accountOf(me);
    const r = await erase(me, me);
    expect(r.status).toBe(202);
    await whole(await jobOf(r));
    expect(await count("SELECT COUNT(*) AS n FROM accounts WHERE id = ?1", acc)).toBe(0);
    expect(await count("SELECT COUNT(*) AS n FROM identities WHERE email = ?1", other)).toBe(1);
    expect(await count("SELECT COUNT(*) AS n FROM audit_log WHERE action = 'account.delete' AND actor_email LIKE 'deleted:%' AND json_extract(detail, '$.by_person') = 1")).toBeGreaterThan(0);
    expect(await naming([me])).toEqual([]);
  });

  it("is refused to the only administrator, and allowed while another is left", async () => {
    const me = freshEmail("boss");
    await enrollDevice("PC", me);
    await allow(true);
    await run("INSERT INTO admins (email, added_by, added_at) VALUES (?1, ?2, ?3)", me, ADMIN, Date.now());
    const alone = withVars({ BOOTSTRAP_ADMINS: "" });
    await run("DELETE FROM admins WHERE email <> ?1", me);
    const r = await erase(me, me, alone);
    expect(r.status).toBe(409);
    expect((await jsonOf(r)).error).toBe("last_admin");
    // the configured administrator is another one
    expect((await erase(me, me)).status).toBe(202);
    expect((await erase(ADMIN, ADMIN)).status).not.toBe(202);
  });
});

describe("around it", () => {
  it("the nightly clean-up does both, and a merge takes along what the source had noted", async () => {
    await line(Date.now() - 400 * DAY, "server", "test.nightly", null);
    await runCron(E());
    expect(await count("SELECT COUNT(*) AS n FROM audit_log WHERE action = 'test.nightly'")).toBe(0);
    const [a, b] = [freshEmail("into"), freshEmail("from")];
    await enrollDevice("A", a);
    await enrollDevice("B", b);
    const [target, source] = [await accountOf(a), await accountOf(b)];
    await run("UPDATE accounts SET former_addresses = '[\"x@example.org\"]' WHERE id = ?1", source);
    expect((await call(`/app/api/admin/accounts/${target}/merge`, { method: "POST", as: ADMIN, json: { source } })).status).toBe(200);
    expect((await q("SELECT former_addresses AS f FROM accounts WHERE id = ?1", target).first<{ f: string }>())!.f).toBe('["x@example.org"]');
  });
});
