// DESIGN section 95: an administrator deletes an account completely. It cannot be undone.
import { runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { describe, expect, it, vi } from "vitest";
import { TABLES, advanceDeletion, runDeletions, SWEEP_AFTER_MS } from "../../src/accountDelete";
import { runCron } from "../../src/gc";
import { blobPut, profileStub } from "../../src/profiles";
import { blobKey, ulid } from "../../src/util";
import { ADMIN, WRAPPED, call, enrollDevice, ensureAccount, freshEmail, jsonOf, newProfile, randHex, type Dev } from "./helpers";

const q = (sql: string, ...v: unknown[]) => env.DB.prepare(sql).bind(...v);
const count = async (sql: string, ...v: unknown[]) => (await q(sql, ...v).first<{ n: number }>())!.n;
const run = (sql: string, ...v: unknown[]) => q(sql, ...v).run();
const A = "/app/api/admin";

interface Blob {
  id: string;
  data: Uint8Array;
}
const newBlob = (): Blob => ({ id: randHex(), data: crypto.getRandomValues(new Uint8Array(64)) });
async function put(dev: Dev, b = newBlob()): Promise<Blob> {
  const r = await call(`/api/blobs/${b.id}`, { method: "PUT", token: dev.access, body: b.data });
  expect([200, 201]).toContain(r.status);
  return b;
}
async function commit(dev: Dev, pid: string, base: string | null, blobs: Blob[], manifest = newBlob()): Promise<string> {
  await put(dev, manifest);
  const r = await call(`/api/profiles/${pid}/layers/common/commits`, {
    method: "POST",
    token: dev.access,
    json: { base, manifest_blob: manifest.id, size: 1, blobs: blobs.map((b) => b.id) },
  });
  expect(r.status).toBe(201);
  return (await jsonOf(r)).id;
}

interface Person {
  email: string;
  second: string;
  acc: string;
  name: string;
  devs: Dev[];
  keyId: string;
  profiles: string[];
  snapshots: string[];
  blobs: string[];
  /** strings that stand for this person anywhere in the database */
  marks: string[];
}

let people = 0;

/** An account with something in every table that can hold something of it. `shared` is a file another account holds too. */
async function person(shared: Blob, o: { admin?: boolean } = {}): Promise<Person> {
  const n = ++people;
  const email = freshEmail(`gone${n}x`);
  const second = freshEmail(`other${n}x`);
  const dev = await enrollDevice(`computer-${n}-one`, email);
  const dev2 = await enrollDevice(`computer-${n}-two`, email);
  const acc = await ensureAccount(email);
  const name = `Person Number ${n}x`;
  await call("/app/api/account", { method: "PATCH", as: email, json: { name } });
  expect((await call(`${A}/accounts/${acc}/identities`, { method: "POST", as: ADMIN, json: { email: second } })).status).toBe(201);
  expect((await call("/api/me?held=", { token: dev.access })).status).toBe(200);
  const p1 = await newProfile(dev, `profile-${n}-one`);
  const p2 = await newProfile(dev, `profile-${n}-two`);
  const keyId = (await q("SELECT key_id FROM account_keys WHERE account_id = ?1", acc).first<{ key_id: string }>())!.key_id;
  const own = [await put(dev), await put(dev)];
  await put(dev, shared);
  const s1 = await commit(dev, p1, null, [own[0]!, shared]);
  const s2 = await commit(dev, p1, s1, [own[1]!, shared]);
  const s3 = await commit(dev2, p2, null, [own[0]!]);
  expect((await call("/api/devices/me/variants", { method: "PUT", token: dev.access, json: [{ profile_id: p1, family: "firefox", local_name: "default" }] })).status).toBe(200);
  expect((await call("/api/bases", { method: "PUT", token: dev.access, json: { bases: [{ profile_id: p1, layer: "common", snapshot_id: s2 }] } })).status).toBe(200);
  expect((await call(`/app/api/profiles/${p2}`, { method: "PATCH", as: email, json: { deleted: true } })).status).toBe(200);
  await call("/app/api/enrollments/preview", { method: "POST", as: email, json: { user_code: "ZZZZ-ZZZZ" } });
  const manifests = (await q("SELECT manifest_blob AS id FROM snapshots WHERE profile_id IN (?1, ?2)", p1, p2).all<{ id: string }>()).results.map((r) => r.id);

  // the tables the calls above do not reach
  const [d1, d2] = [dev.deviceId, dev2.deviceId];
  const block = ulid();
  const now = Date.now();
  const stmts: [string, ...unknown[]][] = [
    ["INSERT INTO key_verifier_votes (key_id, device_id, hash, created_at) VALUES (?1, ?2, 'h', 1)", keyId, d2],
    ["INSERT INTO key_endorsements (key_id, endorsed_by, account_id, endorsement, created_by_device, created_at) VALUES (?1, ?1, ?2, 'e', ?3, 1)", keyId, acc, d1],
    ["INSERT INTO self_delete_codes (account_id, hash, expires_at, sent, created_at) VALUES (?1, 'x', 1, '[]', ?2)", acc, Date.now()],
    ["INSERT INTO account_retention (account_id, keep_last, updated_at, updated_by) VALUES (?1, 5, 1, ?2)", acc, ADMIN],
    ["INSERT OR IGNORE INTO usage_daily (account_id, day, used_bytes, snapshot_count) VALUES (?1, 1, 1, 1)", acc],
    ["INSERT INTO problem_reports (number, account_id, device_id, device_name, version, words, body, at) VALUES (?1, ?2, ?3, 'Work', '1', 'x', '{}', ?4)", ulid(), acc, d1, Date.now()],
    ["INSERT OR IGNORE INTO usage_counters (account_id, day, requests) VALUES (?1, 99999, 1)", acc],
    ["INSERT OR IGNORE INTO backup_group_profiles (profile_id, group_id) VALUES (?1, 'group')", p1],
    [
      "INSERT INTO backup_changes (id, at, actor, action, name, accounts, entries, old, until) VALUES (?1, 1, ?2, 'account.quota', ?3, 1, ?4, ?5, 9000000000000)",
      ulid(),
      o.admin ? email : ADMIN,
      name,
      JSON.stringify([{ k: "account_quota", id: acc, before: null, after: 1 }, { k: "profile", id: p1, before: null, after: "group" }]),
      JSON.stringify({ a: { [acc]: { l: 1, r: [1, 0, 0, 0, 0, 0] } }, p: { [p1]: [1, 0, 0, 0, 0, 0] } }),
    ],
    ["INSERT INTO device_hardware (device_id, part, kind, hash, key_id, seen_at) VALUES (?1, 0, 'disk', ?2, 'abcd1234', 1)", d1, `hw${n}`],
    ["INSERT INTO hardware_blocks (id, device_id, account_id, key_id, reason, blocked_by, blocked_at) VALUES (?1, ?2, ?3, 'abcd1234', ?4, ?5, 1)", block, d2, acc, `lost by ${email}`, ADMIN],
    // the block stays when its account goes, with its parts and the id of the computer (see expectGone)
    ["INSERT INTO hardware_block_parts (block_id, part, kind, hash) VALUES (?1, 0, 'disk', ?2)", block, `bk${n}`],
    ["INSERT INTO hardware_exceptions (id, block_id, parts, made_by, made_at) VALUES (?1, ?2, '[]', ?3, ?4)", ulid(), block, o.admin ? email : ADMIN, now],
    [
      `INSERT INTO hardware_refusals (id, at, user_code, account_id, name, block_device_id, kinds, shared, of_parts, parts, key_id)
       VALUES (?1, 1, 'ABCD-EFGH', ?2, ?3, 'gone', '[]', 2, 3, '[]', 'abcd1234')`,
      ulid(), acc, `computer-${n}-three`,
    ],
    ["INSERT INTO removed_profiles (id, account_id, deleted_at, removed_at, done) VALUES (?1, ?2, 1, 1, 1)", ulid(), acc],
    ["INSERT INTO signup_requests (email, status, created_at, decided_by) VALUES (?1, 'approved', 1, ?2) ON CONFLICT (email) DO NOTHING", second, ADMIN],
    [
      `INSERT INTO invites (email, alias, name, created_at, created_by, expires_at, account_id, mail_state, list_state, list_added_by_us, alias_added_by_us)
       VALUES (?1, ?2, ?3, 1, ?4, 2, ?5, 'sent', 'done', 1, 0)`,
      email, second, name, ADMIN, acc,
    ],
    ["INSERT INTO access_list_additions (email, requested_at) VALUES (?1, 1)", second],
    ["INSERT INTO access_list_parked (list_id, email, list_name, parked_at) VALUES ('old', ?1, 'staff', 1)", second],
    // what only other rows say about an administrator
    ["INSERT OR REPLACE INTO server_settings (key, value, updated_at, updated_by) VALUES (?1, 'x', 1, ?2)", `test-${n}`, o.admin ? email : ADMIN],
    ["INSERT INTO audit_log (id, at, actor_email, action, target, detail) VALUES (?1, ?2, ?3, 'identity.detach', ?4, ?5)", ulid(), now - 5000, ADMIN, "somewhere", JSON.stringify({ email: second })],
  ];
  if (o.admin) stmts.push(["INSERT INTO admins (email, added_by, added_at) VALUES (?1, ?2, ?3)", email, ADMIN, now]);
  for (const [sql, ...v] of stmts) await run(sql, ...v);

  return {
    email,
    second,
    acc,
    name,
    devs: [dev, dev2],
    keyId,
    profiles: [p1, p2],
    snapshots: [s1, s2, s3],
    blobs: [...own.map((b) => b.id), ...manifests],
    marks: [],
  };
}

function marksOf(p: Person, n = p): string[] {
  const num = /Number (\d+)x/.exec(p.name)![1];
  return [n.acc, n.keyId, n.email, n.second, n.name, `computer-${num}-`, `profile-${num}-`, `hw${num}"`, ...n.devs.map((d) => d.deviceId), ...n.profiles, ...n.snapshots, ...n.blobs];
}

const tables = async () =>
  (await env.DB.prepare("SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' AND name NOT LIKE '\\_cf_%' ESCAPE '\\' AND name != 'd1_migrations'").all<{ name: string }>())
    .results.map((r) => r.name);

/** Every row of every table that names one of the marks, as "table row". */
async function rowsNaming(marks: string[]): Promise<string[]> {
  const out: string[] = [];
  for (const t of await tables()) {
    for (const row of (await env.DB.prepare(`SELECT * FROM ${t}`).all()).results) {
      const s = JSON.stringify(row) + '"';
      if (marks.some((m) => s.includes(m))) out.push(`${t} ${JSON.stringify(row)}`);
    }
  }
  return out.sort();
}

const inR2 = async (ids: string[]) => (await Promise.all(ids.map((id) => env.BLOBS.head(blobKey(id))))).filter(Boolean).length;

const start = (p: Person, confirm = p.email, as = ADMIN) => call(`${A}/accounts/${p.acc}/delete`, { method: "POST", as, json: { confirm } });
async function begin(p: Person): Promise<string> {
  const r = await start(p);
  expect(r.status).toBe(202);
  return (await jsonOf(r)).deletion_id;
}
const status = async (id: string) => jsonOf(await call(`${A}/deletions/${id}`, { as: ADMIN }));
/** Time passes: the second round is due, and what a stopped runner held is free again. */
async function later(id: string) {
  await run("UPDATE account_deletions SET not_before = 0, lease_until = NULL, next_at = NULL WHERE id = ?1", id);
  await run("UPDATE blobs SET finish_until = 0 WHERE finisher IS NOT NULL");
}
async function finish(id: string) {
  await later(id);
  await advanceDeletion(env, id, Date.now() + 60_000);
  expect((await status(id)).state).toBe("done");
}

/** Nothing of `p` is left but what stays on purpose. */
async function expectGone(p: Person, id: string, shared: Blob) {
  // a block is kept on purpose: it names the computer it was made for, and nothing of the person
  const left = (await rowsNaming(marksOf(p))).filter((r) => !r.startsWith("access_list_removals ") && !r.startsWith("hardware_blocks "));
  expect(left).toEqual([]);
  const block = await q("SELECT * FROM hardware_blocks WHERE device_id = ?1", p.devs[1]!.deviceId).first<Record<string, unknown>>();
  expect(block).toMatchObject({ account_id: null, reason: null });
  expect(await count("SELECT COUNT(*) AS n FROM hardware_block_parts WHERE block_id = ?1", block!.id)).toBe(1);
  expect(await count("SELECT COUNT(*) AS n FROM accounts WHERE id = ?1", p.acc)).toBe(0);
  expect(await count("SELECT COUNT(*) AS n FROM blob_owners WHERE account_id = ?1", p.acc)).toBe(0);
  expect(await inR2(p.blobs)).toBe(0);
  expect(await inR2([shared.id])).toBe(1);
  const note = await q("SELECT * FROM account_deletions WHERE id = ?1", id).first<Record<string, unknown>>();
  expect(note).toMatchObject({ state: "done", emails: null, ids: null, account_id: id, requested_by: ADMIN, error_code: null });
  expect(JSON.parse(note!.counts as string)).toMatchObject({ devices: 2, profiles: 2, versions: 3 });
  // on the login list only what foxsync put there itself
  expect((await q("SELECT email FROM access_list_removals WHERE email IN (?1, ?2)", p.email, p.second).all()).results).toEqual([{ email: p.email }]);
}

async function seeded(o: { admin?: boolean } = {}) {
  const shared = newBlob();
  const stays = await person(shared);
  const goes = await person(shared, o);
  return { shared, stays, goes };
}

describe("the schema", () => {
  const identifying = /(^|_)(account|device|profile|key)_id$|email|address|^alias$|actor|recipient|_by(_device)?$|^username$/;

  it("has a deletion step or a reason to stay for every table and every column that names somebody", async () => {
    const all = await tables();
    expect(all.filter((t) => !TABLES[t])).toEqual([]);
    expect(Object.keys(TABLES).filter((t) => !all.includes(t))).toEqual([]);
    for (const t of all) {
      const cols = (await env.DB.prepare(`SELECT name FROM pragma_table_info('${t}')`).all<{ name: string }>()).results.map((r) => r.name);
      const said = [...(TABLES[t]!.refs ?? []), ...(TABLES[t]!.names ?? [])];
      expect({ t, missing: cols.filter((c) => identifying.test(c) && !said.includes(c)) }).toEqual({ t, missing: [] });
      expect({ t, unknown: said.filter((c) => !cols.includes(c)) }).toEqual({ t, unknown: [] });
      expect(TABLES[t]!.why.length).toBeGreaterThan(5);
    }
  });

  it("the test account has a row in every table a deletion empties", async () => {
    const { goes } = await seeded({ admin: true });
    const named = new Set((await rowsNaming(marksOf(goes))).map((r) => r.split(" ")[0]));
    // counters that only hold numbers for a day, and the two a start over fills
    const own = new Set(["key_resets", "key_reset_blobs"]);
    const empty = Object.entries(TABLES).filter(([t, v]) => v.step !== "keep" && !own.has(t) && !named.has(t)).map(([t]) => t);
    expect(empty).toEqual([]);
  });
});

describe("deleting an account", () => {
  it("removes everything of it and nothing of another, which holds a file of the same hash", async () => {
    const { shared, stays, goes } = await seeded({ admin: true });
    const theirs = async () => (await rowsNaming(marksOf(stays))).filter((r) => !r.startsWith("gc_state "));
    const before = await theirs();
    const preview = await jsonOf(await call(`${A}/accounts/${goes.acc}/deletion-preview`, { as: ADMIN }));
    expect(preview).toMatchObject({ name: goes.name, emails: 2, devices: 2, profiles: 2, versions: 3, confirm_with: "email", refused: null, deletion_id: null });
    expect(preview.bytes).toBeGreaterThan(0);

    const id = await begin(goes);
    expect((await status(id)).step).toBe("profiles");
    await advanceDeletion(env, id, Date.now() + 60_000);
    // the first round is over; the second waits
    const waiting = await status(id);
    expect(waiting).toMatchObject({ state: "running", step: "sweep", name: goes.name, list_pending: 1 });
    expect(waiting.waits_until).toBeGreaterThan(Date.now() + SWEEP_AFTER_MS - 60_000);
    await advanceDeletion(env, id, Date.now() + 60_000);
    expect((await status(id)).state).toBe("running");

    await finish(id);
    await expectGone(goes, id, shared);
    expect(await theirs()).toEqual(before);
    expect(await inR2(stays.blobs)).toBe(stays.blobs.length);
    expect((await call(`/api/blobs/${shared.id}`, { token: stays.devs[0]!.access })).status).toBe(200);
    expect((await call("/api/me", { token: stays.devs[0]!.access })).status).toBe(200);
    expect(await status(id)).toMatchObject({ state: "done", name: null, list_pending: null, error_code: null });
    for (const p of goes.profiles) {
      await runInDurableObject(profileStub(env, p), async (_o, state) => {
        expect(state.storage.sql.exec("SELECT COUNT(*) AS n FROM heads").one().n).toBe(0);
        expect(state.storage.sql.exec("SELECT COUNT(*) AS n FROM cur").one().n).toBe(0);
        expect(await state.storage.get("purged")).toBe(1);
      });
    }
    // the daily job afterwards finds nothing to trip over
    await runCron(env);
    expect(await theirs()).toEqual(before);

    // the line about the deletion says who and how much, not whom
    const line = await q("SELECT actor_email, detail FROM audit_log WHERE action = 'account.delete' AND target = ?1", id).first<{ actor_email: string; detail: string }>();
    expect(line!.actor_email).toBe(ADMIN);
    expect(Object.keys(JSON.parse(line!.detail)).sort()).toEqual(["bytes", "devices", "profiles"]);
    // older lines stay with their action and time
    expect(await count("SELECT COUNT(*) AS n FROM audit_log WHERE actor_email = ?1 AND action = 'account.rename' AND detail = '{\"removed\":true}'", `deleted:${id}`)).toBe(1);
  });

  it("its computers are told what a removed computer is told, and the person can be invited again", async () => {
    const { goes, stays } = await seeded();
    const id = await begin(goes);
    for (const d of goes.devs) {
      const me = await call("/api/me", { token: d.access });
      expect(me.status).toBe(401);
      const t = await call("/api/token", { method: "POST", json: { refresh_token: d.refresh } });
      expect(t.status).toBe(401);
      expect((await jsonOf(t)).error).toBe("invalid_refresh_token");
    }
    expect((await jsonOf(await call("/app/api/session", { as: goes.email }))).account).toBeNull();
    // at once: a new account for the same address, which the second round leaves alone
    const fresh = await ensureAccount(goes.email);
    expect(fresh).not.toBe(goes.acc);
    const dev = await enrollDevice("again", goes.email);
    await finish(id);
    expect((await jsonOf(await call("/app/api/session", { as: goes.email }))).account.id).toBe(fresh);
    expect((await call("/api/me", { token: dev.access })).status).toBe(200);
    expect(await count("SELECT COUNT(*) AS n FROM audit_log WHERE action = 'signup.approve' AND target = ?1", goes.email)).toBe(1);
    expect((await call("/api/me", { token: stays.devs[0]!.access })).status).toBe(200);
  });

  it("an administrator who is deleted leaves only deleted:<id> where their address said who did something", async () => {
    const { goes, stays } = await seeded({ admin: true });
    // as administrator: a line about somebody else, from the website and from a computer
    expect((await call(`${A}/accounts/${stays.acc}/disable`, { method: "POST", as: goes.email })).status).toBe(200);
    await run("INSERT INTO audit_log (id, at, actor_email, action, target, detail) VALUES (?1, ?2, ?3, 'account.enable', ?4, NULL)", ulid(), Date.now(), `device:${goes.email}`, stays.acc);
    await run("INSERT INTO backup_groups (id, name, keep_last, keep_hourly, keep_daily, keep_weekly, keep_monthly, keep_yearly, created_at, updated_at, updated_by) VALUES (?1, ?1, 1, 1, 1, 1, 1, 1, 1, 1, ?2)", ulid(), goes.email);
    const id = await begin(goes);
    await finish(id);
    const lines = await q("SELECT actor_email, action, target FROM audit_log WHERE target = ?1 AND action IN ('account.disable', 'account.enable') ORDER BY action", stays.acc).all();
    expect(lines.results).toEqual([
      { actor_email: `deleted:${id}`, action: "account.disable", target: stays.acc },
      { actor_email: `deleted:${id}`, action: "account.enable", target: stays.acc },
    ]);
    expect(await count("SELECT COUNT(*) AS n FROM backup_groups WHERE updated_by = ?1", `deleted:${id}`)).toBe(1);
    expect(await count("SELECT COUNT(*) AS n FROM admins WHERE email = ?1", goes.email)).toBe(0);
  });

  it("accounts merged into it before are forgotten in the log too", async () => {
    const { goes } = await seeded();
    const old = freshEmail("merged");
    const oldAcc = await ensureAccount(old, "Merged Away Name");
    expect((await call(`${A}/accounts/${goes.acc}/merge`, { method: "POST", as: ADMIN, json: { source: oldAcc } })).status).toBe(200);
    const id = await begin(goes);
    await finish(id);
    expect(await rowsNaming([oldAcc, old, "Merged Away Name"])).toEqual([]);
  });
});

describe("refusals", () => {
  const refused = async (r: Promise<Response>, code: string, status = 409) => {
    const res = await r;
    expect([res.status, (await jsonOf(res)).error]).toEqual([status, code]);
  };

  it("needs an administrator of the website", async () => {
    const { goes, stays } = await seeded();
    for (const path of [`${A}/accounts/${goes.acc}/deletion-preview`, `${A}/deletions`, `${A}/deletions/${ulid()}`]) {
      expect((await call(path, { as: stays.email })).status).toBe(403);
    }
    expect((await start(goes, goes.email, stays.email)).status).toBe(403);
    expect((await call(`${A}/deletions/${ulid()}/run`, { method: "POST", as: stays.email, json: {} })).status).toBe(403);
    // no route for computers, and none from another site
    expect((await call(`/api/admin/accounts/${goes.acc}/delete`, { method: "POST", token: stays.devs[0]!.access, json: { confirm: goes.email } })).status).toBe(404);
    expect((await call(`${A}/accounts/${goes.acc}/delete`, { method: "POST", as: ADMIN, json: { confirm: goes.email }, headers: { origin: "https://evil.example.org" } })).status).toBe(403);
    expect(await count("SELECT COUNT(*) AS n FROM account_deletions WHERE account_id = ?1", goes.acc)).toBe(0);
  });

  it("checks what was typed and the ids", async () => {
    const { goes, stays } = await seeded();
    for (const typed of ["", goes.name, stays.email, "gone@example.org", goes.email + "x"]) await refused(start(goes, typed), "confirm_mismatch");
    for (const confirm of [undefined, 1, null, ["a"], "x".repeat(300)]) {
      await refused(call(`${A}/accounts/${goes.acc}/delete`, { method: "POST", as: ADMIN, json: { confirm } }), "invalid_confirm", 400);
    }
    await refused(call(`${A}/accounts/nonsense/delete`, { method: "POST", as: ADMIN, json: { confirm: "x" } }), "invalid_id", 400);
    await refused(call(`${A}/accounts/${ulid()}/delete`, { method: "POST", as: ADMIN, json: { confirm: "x" } }), "account_not_found", 404);
    await refused(call(`${A}/deletions/${ulid()}`, { as: ADMIN }), "deletion_not_found", 404);
    await refused(call(`${A}/deletions?state=x`, { as: ADMIN }), "invalid_state", 400);
    expect(await count("SELECT COUNT(*) AS n FROM accounts WHERE id = ?1 AND deleting_at IS NULL", goes.acc)).toBe(1);
    // the second address does as well, in any case
    expect((await start(goes, `  ${goes.second.toUpperCase()} `)).status).toBe(202);
  });

  it("an account without an address is confirmed by its name", async () => {
    const acc = ulid();
    await run("INSERT INTO accounts (id, name, created_at) VALUES (?1, 'Nameless Box', 1)", acc);
    const del = (confirm: string) => call(`${A}/accounts/${acc}/delete`, { method: "POST", as: ADMIN, json: { confirm } });
    await refused(del(""), "confirm_mismatch");
    expect((await del("Nameless Box")).status).toBe(202);
  });

  it("not the own account, not a bootstrap administrator's, not during a start over", async () => {
    const { goes } = await seeded({ admin: true });
    await refused(start(goes, goes.email, goes.email), "own_account");
    expect((await jsonOf(await call(`${A}/accounts/${goes.acc}/deletion-preview`, { as: goes.email }))).refused).toBe("own_account");
    const boot = await ensureAccount("boot2@example.org");
    await refused(call(`${A}/accounts/${boot}/delete`, { method: "POST", as: ADMIN, json: { confirm: "boot2@example.org" } }), "bootstrap_admin");
    await run("INSERT INTO key_resets (account_id, started_at, actor, full) VALUES (?1, 1, 'x@example.org', 1)", goes.acc);
    await refused(start(goes), "start_over_running");
    await run("DELETE FROM key_resets WHERE account_id = ?1", goes.acc);
    expect((await start(goes)).status).toBe(202);
  });

  it("not when the one asking is no administrator any more in the moment of the deletion", async () => {
    const { goes, stays } = await seeded({ admin: true });
    await run("INSERT INTO admins (email, added_by, added_at) VALUES (?1, 'x@example.org', 1)", stays.email);
    // the administrator is removed between the look and the batch
    const batch = env.DB.batch.bind(env.DB);
    const spy = vi.spyOn(env.DB, "batch").mockImplementation(async (s) => {
      // the long batch of the request is the one that locks
      if (s.length > 5) await run("DELETE FROM admins WHERE email = ?1", stays.email);
      return batch(s);
    });
    const r = await start(goes, goes.email, stays.email);
    spy.mockRestore();
    expect(r.status).toBe(403);
    expect(await count("SELECT COUNT(*) AS n FROM accounts WHERE id = ?1 AND deleting_at IS NULL", goes.acc)).toBe(1);
    expect(await count("SELECT COUNT(*) AS n FROM identities WHERE account_id = ?1", goes.acc)).toBe(2);
    expect(await count("SELECT COUNT(*) AS n FROM refresh_tokens WHERE device_id = ?1", goes.devs[0]!.deviceId)).toBeGreaterThan(0);
  });

  it("asked twice, also at once, is one deletion", async () => {
    const { goes } = await seeded();
    const [a, b] = await Promise.all([start(goes), start(goes)]);
    const ids = [(await jsonOf(a)).deletion_id, (await jsonOf(b)).deletion_id];
    expect(ids[0]).toBe(ids[1]);
    expect(await begin(goes)).toBe(ids[0]);
    expect(await count("SELECT COUNT(*) AS n FROM audit_log WHERE action = 'account.delete' AND target = ?1", ids[0])).toBe(1);
    const list = await jsonOf(await call(`${A}/deletions?state=running`, { as: ADMIN }));
    expect(list.deletions.map((d: { id: string }) => d.id)).toContain(ids[0]);
  });
});

/** An env whose process dies after its `n`-th call to the database, the bucket or a Durable Object. */
function dying(n: number) {
  let calls = 0;
  const tick = async <T>(p: () => Promise<T>): Promise<T> => {
    if (calls >= n) throw new Error("stopped");
    const v = await p();
    if (++calls === n) throw new Error("stopped");
    return v;
  };
  type W = { s: D1PreparedStatement };
  const wrap = (s: D1PreparedStatement): any => ({
    s,
    bind: (...v: unknown[]) => wrap(s.bind(...v)),
    first: () => tick(() => s.first()),
    all: () => tick(() => s.all()),
    run: () => tick(() => s.run()),
  });
  const DB = { prepare: (sql: string) => wrap(env.DB.prepare(sql)), batch: (l: W[]) => tick(() => env.DB.batch(l.map((x) => x.s))) };
  const BLOBS = { delete: (k: string[]) => tick(() => env.BLOBS.delete(k)), head: (k: string) => tick(() => env.BLOBS.head(k)) };
  const PROFILE_DO = {
    jurisdiction: () => {
      throw new Error("not locally");
    },
    idFromName: (x: string) => env.PROFILE_DO.idFromName(x),
    get: (i: DurableObjectId) => {
      const stub = env.PROFILE_DO.get(i);
      return { purge: () => tick(async () => stub.purge()), forget: () => tick(async () => stub.forget()) };
    },
  };
  const e = new Proxy(env, { get: (t, k) => (k === "DB" ? DB : k === "BLOBS" ? BLOBS : k === "PROFILE_DO" ? PROFILE_DO : Reflect.get(t, k)) });
  return { env: e as unknown as Env, died: () => calls >= n };
}

describe("stopped part way", () => {
  it("after every single call, in the first round and in the second, it goes on and ends the same", { timeout: 600_000 }, async () => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    const shared = newBlob();
    const stays = await person(shared);
    const theirs = async () => (await rowsNaming(marksOf(stays))).filter((r) => !r.startsWith("gc_state "));
    const before = await theirs();
    let points = 0;
    for (const round of ["first", "second"] as const) {
      for (let n = 1; ; n++) {
        const goes = await person(shared, { admin: n % 2 === 0 });
        const id = await begin(goes);
        if (round === "second") {
          await advanceDeletion(env, id, Date.now() + 60_000, { steps: 200, chunk: 1 });
          // a request that was let in before wrote a few rows
          await run("INSERT OR IGNORE INTO commit_counts (account_id, day, n) VALUES (?1, 2, 1)", goes.acc);
          await run("INSERT OR IGNORE INTO key_signs (key_id, device_id) VALUES (?1, ?2)", goes.keyId, goes.devs[0]!.deviceId);
          await later(id);
        }
        const d = dying(n);
        await advanceDeletion(d.env, id, Date.now() + 60_000, { steps: 200, chunk: 1 }).catch(() => {});
        const stopped = d.died();
        await later(id);
        await advanceDeletion(env, id, Date.now() + 60_000, { steps: 200, chunk: 1 });
        await finish(id);
        await expectGone(goes, id, shared);
        if (!stopped) break;
        points++;
      }
    }
    expect(points).toBeGreaterThan(40);
    expect(await theirs()).toEqual(before);
    expect(await inR2(stays.blobs)).toBe(stays.blobs.length);
    vi.restoreAllMocks();
  });

  it("one slice a run, run again and again", async () => {
    const { shared, goes } = await seeded();
    const id = await begin(goes);
    let runs = 0;
    for (; (await status(id)).state !== "done" && runs < 100; runs++) {
      await later(id);
      await advanceDeletion(env, id, Date.now() + 60_000, { steps: 4, chunk: 1 });
    }
    expect(runs).toBeGreaterThan(2);
    await expectGone(goes, id, shared);
    await advanceDeletion(env, id, Date.now() + 60_000);
    await expectGone(goes, id, shared);
  });

  it("two runners at once, and only one works", async () => {
    const { shared, goes } = await seeded();
    const id = await begin(goes);
    await Promise.all([advanceDeletion(env, id, Date.now() + 60_000), advanceDeletion(env, id, Date.now() + 60_000), call(`${A}/deletions/${id}/run`, { method: "POST", as: ADMIN, json: {} })]);
    await later(id);
    await Promise.all([advanceDeletion(env, id, Date.now() + 60_000), runDeletions(env, Date.now() + 60_000)]);
    await finish(id);
    await expectGone(goes, id, shared);
  });

  it("a failure is shown and the cron takes it up again", async () => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    const { shared, goes } = await seeded();
    const id = await begin(goes);
    const spy = vi.spyOn(env.BLOBS, "delete").mockRejectedValue(new Error("no bucket today"));
    await advanceDeletion(env, id, Date.now() + 60_000);
    spy.mockRestore();
    expect(await status(id)).toMatchObject({ state: "failed", step: "blobs", error_code: "storage_unavailable" });
    await later(id);
    await runDeletions(env, Date.now() + 60_000);
    await later(id);
    await runDeletions(env, Date.now() + 60_000);
    expect(await status(id)).toMatchObject({ state: "done", error_code: null });
    await expectGone(goes, id, shared);
    vi.restoreAllMocks();
  });

  it("the page's run route does the work and answers with the progress", async () => {
    const { goes } = await seeded();
    const id = await begin(goes);
    const r = await call(`${A}/deletions/${id}/run`, { method: "POST", as: ADMIN, json: {} });
    expect(r.status).toBe(200);
    expect(await jsonOf(r)).toMatchObject({ id, state: "running", step: "sweep" });
  });
});

describe("what was under way", () => {
  it("a commit in the Durable Object writes nothing after it", async () => {
    const { shared, goes } = await seeded();
    const pid = goes.profiles[0]!;
    const head = (await q("SELECT snapshot_id AS id FROM layer_heads WHERE profile_id = ?1", pid).first<{ id: string }>())!.id;
    const manifest = await put(goes.devs[0]!);
    goes.blobs.push(manifest.id);
    const input = { profileId: pid, layer: "common" as const, deviceId: goes.devs[0]!.deviceId, base: head, mergeParent: null, manifestBlob: manifest.id, size: 1, blobs: [] };
    const id = await begin(goes);
    // one that was let in just before, racing the removal
    const [late] = await Promise.all([profileStub(env, pid).commit(input), advanceDeletion(env, id, Date.now() + 60_000)]);
    expect(["ok", "gone", "conflict"]).toContain(late.status);
    if (late.status === "ok") goes.snapshots.push(late.id);
    expect((await profileStub(env, pid).commit(input)).status).toBe("gone");
    expect((await profileStub(env, pid).setHead(pid, "common", head)).status).toBe("gone");
    await finish(id);
    goes.blobs = goes.blobs.filter((b) => b !== manifest.id);
    await expectGone(goes, id, shared);
    expect((await profileStub(env, pid).commit(input)).status).toBe("gone");
  });

  it("an upload gives the account no file any more", async () => {
    const { shared, goes } = await seeded();
    const id = await begin(goes);
    const upload = async () => {
      const b = newBlob();
      await blobPut(new Request("http://localhost/x", { method: "PUT", body: b.data }), env, goes.acc, b.id).catch(() => {});
      return b.id;
    };
    const early = await upload();
    expect(await count("SELECT COUNT(*) AS n FROM blob_owners WHERE blob_id = ?1", early)).toBe(0);
    await advanceDeletion(env, id, Date.now() + 60_000);
    const late = await upload();
    // one that got its ownership in all the same (an older Worker during a rollout) goes in the second round
    const older = await upload();
    await run("INSERT INTO blob_owners (account_id, blob_id) VALUES (?1, ?2)", goes.acc, older);
    goes.blobs.push(older);
    await finish(id);
    await expectGone(goes, id, shared);
    const afterwards = await upload();
    expect(await count("SELECT COUNT(*) AS n FROM blob_owners WHERE blob_id IN (?1, ?2, ?3)", early, late, afterwards)).toBe(0);
    // nobody's files: the daily cleanup takes them after its delay
    await run("UPDATE blobs SET created_at = 1, last_seen_at = 1 WHERE id IN (?1, ?2, ?3)", early, late, afterwards);
    await runCron(env);
    expect(await inR2([early, late, afterwards])).toBe(0);
  });
});
