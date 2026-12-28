import { env } from "cloudflare:workers";
import { createScheduledController, createExecutionContext, waitOnExecutionContext } from "cloudflare:test";
import { describe, expect, it } from "vitest";
import worker from "../../src/index";
import pubkeyFile from "../../../agent/internal/release/pubkey.pem";
import { pruneSnapshots } from "../../src/gc";
import { profileStub } from "../../src/profiles";
import { BUILTIN_RULES, selectKeep } from "../../src/retention";
import { resetPublishedVersion } from "../../src/agent";
import { installScript, releasePubkey } from "../../src/install";
import { ULID_RE, sha256hex } from "../../src/util";
import { ADMIN, PUBKEY, USER, baseEnv, call, enrollDevice, ensureAccount, jsonOf, newProfile, putBlob, randHex, signedRelease } from "./helpers";

const e = () => baseEnv();

describe("enrollment + tokens", () => {
  it("happy path: start, admin approve, poll, token, /api/me", async () => {
    await ensureAccount(USER);
    const start = await jsonOf(await call("/api/enroll/start", { method: "POST", json: { name: "laptop", pubkey: PUBKEY } }));
    expect(start.user_code).toMatch(/^[A-HJKMNP-Z2-9]{4}-[A-HJKMNP-Z2-9]{4}$/);
    expect(start.expires_in).toBe(600);

    const pending = await call("/api/enroll/poll", { method: "POST", json: { device_code: start.device_code } });
    expect(pending.status).toBe(428);

    // only admins can list pending codes; a normal user has to type the code
    const list = await jsonOf(await call("/app/api/admin/enrollments", { as: ADMIN }));
    expect(list.enrollments.map((x: any) => x.user_code)).toContain(start.user_code);
    expect((await call("/app/api/admin/enrollments", { as: USER })).status).toBe(403);

    const ap = await call("/app/api/enrollments/approve", { method: "POST", as: USER, json: { user_code: start.user_code.toLowerCase() } });
    expect(ap.status).toBe(200);

    const polled = await call("/api/enroll/poll", { method: "POST", json: { device_code: start.device_code } });
    expect(polled.status).toBe(200);
    const p = await jsonOf(polled);
    expect(p.device_id).toMatch(ULID_RE);
    const tok = await jsonOf(await call("/api/token", { method: "POST", json: { refresh_token: p.refresh_token } }));
    // delivered exactly once, as soon as the token was used
    const again = await call("/api/enroll/poll", { method: "POST", json: { device_code: start.device_code } });
    expect(again.status).toBe(410);
    expect(tok.expires_in).toBe(900);
    const me = await jsonOf(await call("/api/me", { token: tok.access_token }));
    expect(me.device.id).toBe(p.device_id);
    expect(me.keys).toEqual([]);
    expect(me.account).toMatchObject({ name: USER, has_key: false, primary_key_id: null });
    // the approving user's account owns the device
    const own = await jsonOf(await call("/app/api/devices", { as: USER }));
    expect(own.devices.map((d: any) => d.id)).toContain(p.device_id);

    // tokens are stored hashed only
    const rows = await env.DB.prepare("SELECT token_hash FROM access_tokens").all<{ token_hash: string }>();
    for (const r of rows.results) expect(r.token_hash).toMatch(/^[0-9a-f]{64}$/);
    expect(JSON.stringify(rows.results)).not.toContain(tok.access_token);
  });

  it("deny and expiry", async () => {
    const s1 = await jsonOf(await call("/api/enroll/start", { method: "POST", json: { name: "x", pubkey: PUBKEY } }));
    await ensureAccount(USER);
    expect((await call("/app/api/enrollments/deny", { method: "POST", as: USER, json: { user_code: s1.user_code } })).status).toBe(200);
    expect((await call("/api/enroll/poll", { method: "POST", json: { device_code: s1.device_code } })).status).toBe(403);

    const s2 = await jsonOf(await call("/api/enroll/start", { method: "POST", json: { name: "y", pubkey: PUBKEY } }));
    await env.DB.prepare("UPDATE enrollments SET expires_at = ?1 WHERE user_code = ?2").bind(Date.now() - 1, s2.user_code).run();
    expect((await call("/api/enroll/poll", { method: "POST", json: { device_code: s2.device_code } })).status).toBe(410);
    expect((await call("/app/api/enrollments/approve", { method: "POST", as: USER, json: { user_code: s2.user_code } })).status).toBe(404);
    expect((await call("/app/api/enrollments/approve", { method: "POST", as: USER, json: { user_code: "nope" } })).status).toBe(400);
  });

  it("validates enrollment input and rate-limits per IP", async () => {
    expect((await call("/api/enroll/start", { method: "POST", json: { name: "", pubkey: PUBKEY } })).status).toBe(400);
    expect((await call("/api/enroll/start", { method: "POST", json: { name: "a", pubkey: "nope" } })).status).toBe(400);
    expect((await call("/api/enroll/start", { method: "POST", body: "x", headers: { "content-type": "text/plain" } })).status).toBe(415);
    expect((await call("/api/enroll/poll", { method: "POST", json: { device_code: "bad" } })).status).toBe(400);
    const h = { "cf-connecting-ip": "203.0.113.77" };
    const codes: number[] = [];
    for (let i = 0; i < 12; i++) {
      codes.push((await call("/api/enroll/start", { method: "POST", json: { name: "rl", pubkey: PUBKEY }, headers: h })).status);
    }
    expect(codes.filter((c) => c === 200)).toHaveLength(10);
    expect(codes.filter((c) => c === 429)).toHaveLength(2);
  });

  it("rotates refresh tokens; reuse of a rotated token revokes the device", async () => {
    const d = await enrollDevice();
    const r1 = d.refresh;
    const t2 = await jsonOf(await call("/api/token", { method: "POST", json: { refresh_token: r1 } }));
    expect(t2.refresh_token).not.toBe(r1);
    expect((await call("/api/me", { token: t2.access_token })).status).toBe(200);

    // past the retry window a rotated token is stolen-token reuse
    await env.DB.prepare("UPDATE refresh_tokens SET used_at = ?1 WHERE token_hash = ?2")
      .bind(Date.now() - 25 * 3600_000, await sha256hex(r1))
      .run();
    const reuse = await call("/api/token", { method: "POST", json: { refresh_token: r1 } });
    expect(reuse.status).toBe(401);
    expect((await jsonOf(reuse)).error).toBe("token_reuse_detected");

    // device is revoked: the new refresh token and the live access token are dead
    expect((await call("/api/token", { method: "POST", json: { refresh_token: t2.refresh_token } })).status).toBe(401);
    expect((await call("/api/me", { token: t2.access_token })).status).toBe(401);
    const dev = await env.DB.prepare("SELECT revoked_at FROM devices WHERE id = ?1").bind(d.deviceId).first<{ revoked_at: number }>();
    expect(dev?.revoked_at).toBeGreaterThan(0);
  });

  it("admin revoke kills tokens", async () => {
    const d = await enrollDevice();
    expect((await call(`/app/api/devices/${d.deviceId}`, { method: "DELETE", as: USER })).status).toBe(200);
    expect((await call("/api/me", { token: d.access })).status).toBe(401);
    const list = await jsonOf(await call("/app/api/devices", { as: USER }));
    expect(list.devices.find((x: any) => x.id === d.deviceId).revoked_at).toBeGreaterThan(0);
  });
});

describe("auth", () => {
  it("device routes require a valid bearer token", async () => {
    for (const [m, p] of [["GET", "/api/me"], ["GET", "/api/profiles"], ["POST", "/api/profiles"], ["POST", "/api/blobs/check"], ["PUT", `/api/blobs/${randHex()}`]]) {
      expect((await call(p!, { method: m })).status, `${m} ${p}`).toBe(401);
    }
    expect((await call("/api/me", { token: "fsa_" + "A".repeat(43) })).status).toBe(401);
    expect((await call("/api/me", { headers: { authorization: "Bearer junk" } })).status).toBe(401);
  });

  it("expired access token is rejected", async () => {
    const d = await enrollDevice();
    await env.DB.prepare("UPDATE access_tokens SET expires_at = ?1 WHERE device_id = ?2").bind(Date.now() - 1, d.deviceId).run();
    expect((await call("/api/me", { token: d.access })).status).toBe(401);
  });

  it("admin routes: 503 when Access unconfigured, 401 without JWT", async () => {
    const { withVars } = await import("./helpers");
    const noBypass = withVars({ DEV_BYPASS_ACCESS: "false", ACCESS_TEAM_DOMAIN: "", ACCESS_AUD: "" });
    expect((await call("/app/api/session", {}, noBypass)).status).toBe(503);
    const configured = withVars({ DEV_BYPASS_ACCESS: "false", ACCESS_TEAM_DOMAIN: "team.example.org", ACCESS_AUD: "aud123" });
    expect((await call("/app/api/session", {}, configured)).status).toBe(401);
    expect((await call("/app/api/session", { headers: { "Cf-Access-Jwt-Assertion": "a.b.c" } }, configured)).status).toBe(401);
    expect((await call("/app/", {}, noBypass)).status).toBe(503);
  });

  it("admin POST from another site is blocked", async () => {
    await ensureAccount(USER);
    const r = await call("/app/api/enrollments/deny", { method: "POST", as: USER, json: { user_code: "AAAA-AAAA" }, headers: { origin: "https://evil.example" } });
    expect(r.status).toBe(403);
  });
});

describe("blobs", () => {
  it("put / check / get, idempotent, never overwrites", async () => {
    const d = await enrollDevice();
    const id = randHex();
    const data = new TextEncoder().encode("ciphertext-1");
    const r1 = await call(`/api/blobs/${id}`, { method: "PUT", token: d.access, body: data });
    expect(r1.status).toBe(201);
    const r2 = await call(`/api/blobs/${id}`, { method: "PUT", token: d.access, body: new TextEncoder().encode("different") });
    expect(r2.status).toBe(200);
    expect((await jsonOf(r2)).existed).toBe(true);

    const other = randHex();
    const chk = await jsonOf(await call("/api/blobs/check", { method: "POST", token: d.access, json: { ids: [id, other] } }));
    expect(chk.missing).toEqual([other]);

    const g = await call(`/api/blobs/${id}`, { token: d.access });
    expect(g.status).toBe(200);
    expect(await g.text()).toBe("ciphertext-1"); // first write kept
    expect(g.headers.get("content-type")).toBe("application/octet-stream");
    expect((await call(`/api/blobs/${other}`, { token: d.access })).status).toBe(404);
    expect(await env.BLOBS.head(`blobs/${id.slice(0, 2)}/${id}`)).not.toBeNull();
  });

  it("rejects invalid ids, empty and oversize bodies", async () => {
    const d = await enrollDevice();
    for (const bad of ["abc", "G".repeat(64), randHex().toUpperCase(), randHex(31), randHex(33)]) {
      expect((await call(`/api/blobs/${bad}`, { method: "PUT", token: d.access, body: "x" })).status, bad).toBe(400);
      expect((await call(`/api/blobs/${bad}`, { token: d.access })).status, bad).toBe(400);
    }
    expect((await call(`/api/blobs/${randHex()}`, { method: "PUT", token: d.access, body: new Uint8Array(0) })).status).toBe(400);
    const big = new Uint8Array(10 * 1024 * 1024 + 1);
    expect((await call(`/api/blobs/${randHex()}`, { method: "PUT", token: d.access, body: big })).status).toBe(413);
    const ok = new Uint8Array(10 * 1024 * 1024);
    expect((await call(`/api/blobs/${randHex()}`, { method: "PUT", token: d.access, body: ok })).status).toBe(201);
    expect((await call("/api/blobs/check", { method: "POST", token: d.access, json: { ids: ["zz"] } })).status).toBe(400);
  });
});

describe("profiles, commits, rollback", () => {
  async function commit(d: any, pid: string, layer: string, base: string | null, extra: Record<string, unknown> = {}) {
    const manifest = await putBlob(d);
    const res = await call(`/api/profiles/${pid}/layers/${layer}/commits`, {
      method: "POST",
      token: d.access,
      json: { base, manifest_blob: manifest, size: 123, blobs: [], ...extra },
    });
    return { res, manifest };
  }

  it("profile CRUD and strict validation", async () => {
    const d = await enrollDevice();
    const pid = await newProfile(d, "Work");
    expect(pid).toMatch(ULID_RE);
    const list = await jsonOf(await call("/api/profiles", { token: d.access }));
    expect(list.profiles.find((p: any) => p.id === pid).heads).toEqual({ common: null, firefox: null, waterfox: null, chromium: null, chrome: null, brave: null, vivaldi: null, edge: null, opera: null, operagx: null, mapped: null });
    expect(list.profiles.find((p: any) => p.id === pid).family).toBe("gecko");
    expect((await call(`/api/profiles/${pid}`, { method: "PATCH", token: d.access, json: { name: "Home" } })).status).toBe(200);
    expect((await call("/api/profiles", { method: "POST", token: d.access, json: { name: "bad\u0000name" } })).status).toBe(400);
    expect((await call("/api/profiles/not-a-ulid", { method: "PATCH", token: d.access, json: { name: "x" } })).status).toBe(400);
    expect((await call(`/api/profiles/${pid}/layers/bogus/head`, { token: d.access })).status).toBe(400);
    expect((await call(`/api/profiles/${"0".repeat(26)}/layers/common/head`, { token: d.access })).status).toBe(404);
    // admin soft delete hides it from devices
    expect((await call(`/app/api/profiles/${pid}`, { method: "PATCH", as: USER, json: { deleted: true } })).status).toBe(200);
    expect((await call(`/api/profiles/${pid}/layers/common/head`, { token: d.access })).status).toBe(404);
    const after = await jsonOf(await call("/api/profiles", { token: d.access }));
    expect(after.profiles.find((p: any) => p.id === pid)).toBeUndefined();
  });

  it("deleted profile: devices cannot push, delete or restore it; the user can undo; devices can read when it was deleted", async () => {
    const d = await enrollDevice();
    const pid = await newProfile(d, "Gone");
    const c1 = await commit(d, pid, "common", null);
    expect(c1.res.status).toBe(201);
    const head = (await jsonOf(c1.res)).id;
    // a device token cannot delete (only the signed-in user can): the device PATCH only knows "name"
    expect((await call(`/api/profiles/${pid}`, { method: "PATCH", token: d.access, json: { deleted: true } })).status).toBe(400);
    const deletedIds = async () => (await jsonOf(await call("/api/profiles/deleted", { token: d.access }))).profiles.map((x: any) => x.id);
    expect(await deletedIds()).not.toContain(pid);
    // the user deletes
    expect((await call(`/app/api/profiles/${pid}`, { method: "PATCH", as: USER, json: { deleted: true } })).status).toBe(200);
    // no push (a device that missed the news must not bring the profile back) and no head read
    const after = await commit(d, pid, "common", head);
    expect(after.res.status).toBe(404);
    expect((await jsonOf(after.res)).error).toBe("profile_not_found");
    expect((await call(`/api/profiles/${pid}/layers/common/head`, { token: d.access })).status).toBe(404);
    // renaming it is refused too, and a device cannot undelete
    expect((await call(`/api/profiles/${pid}`, { method: "PATCH", token: d.access, json: { name: "Back" } })).status).toBe(404);
    expect((await call(`/api/profiles/${pid}`, { method: "PATCH", token: d.access, json: { deleted: false } })).status).toBe(400);
    // devices can read when it was deleted
    const del = (await jsonOf(await call("/api/profiles/deleted", { token: d.access }))).profiles.find((x: any) => x.id === pid);
    expect(del).toMatchObject({ id: pid, name: "Gone" });
    expect(del.deleted_at).toBeGreaterThan(0);
    // the user undoes it within the retention (the soft delete keeps everything): pushes work again
    expect((await call(`/app/api/profiles/${pid}`, { method: "PATCH", as: USER, json: { deleted: false } })).status).toBe(200);
    expect(await deletedIds()).not.toContain(pid);
    expect((await commit(d, pid, "common", head)).res.status).toBe(201);
  });

  it("commit CAS: success, chain, 409 on stale base, base null only when empty", async () => {
    const d = await enrollDevice();
    const pid = await newProfile(d);
    expect((await jsonOf(await call(`/api/profiles/${pid}/layers/common/head`, { token: d.access }))).head).toBeNull();

    const c1 = await commit(d, pid, "common", null, { blobs: [await putBlob(d), await putBlob(d)] });
    expect(c1.res.status).toBe(201);
    const s1 = (await jsonOf(c1.res)).id;
    expect(s1).toMatch(ULID_RE);
    expect((await jsonOf(await call(`/api/profiles/${pid}/layers/common/head`, { token: d.access }))).head).toBe(s1);
    // other layer unaffected
    expect((await jsonOf(await call(`/api/profiles/${pid}/layers/firefox/head`, { token: d.access }))).head).toBeNull();

    const stale = await commit(d, pid, "common", null);
    expect(stale.res.status).toBe(409);
    expect((await jsonOf(stale.res)).head).toBe(s1);

    const c2 = await commit(d, pid, "common", s1, { merge_parent: s1 });
    expect(c2.res.status).toBe(201);
    const s2 = (await jsonOf(c2.res)).id;
    const snap = await jsonOf(await call(`/api/snapshots/${s2}`, { token: d.access }));
    expect(snap).toMatchObject({ parent_id: s1, merge_parent_id: s1, layer: "common", profile_id: pid, size: 123, device_id: d.deviceId });

    const wrongBase = await commit(d, pid, "common", s1);
    expect(wrongBase.res.status).toBe(409);
    expect((await jsonOf(wrongBase.res)).head).toBe(s2);

    const snaps = await jsonOf(await call(`/api/profiles/${pid}/layers/common/snapshots?limit=1`, { token: d.access }));
    expect(snaps.snapshots.map((s: any) => s.id)).toEqual([s2]);
    const rows = await env.DB.prepare("SELECT COUNT(*) AS n FROM snapshot_blobs WHERE snapshot_id = ?1").bind(s1).first<{ n: number }>();
    expect(rows?.n).toBe(2);
  });

  it("commit validation: missing manifest, bad fields", async () => {
    const d = await enrollDevice();
    const pid = await newProfile(d);
    const url = `/api/profiles/${pid}/layers/waterfox/commits`;
    const missing = await call(url, { method: "POST", token: d.access, json: { base: null, manifest_blob: randHex(), size: 1, blobs: [] } });
    expect(missing.status).toBe(422);
    const m = await putBlob(d);
    for (const body of [
      { base: "nope", manifest_blob: m, size: 1 },
      { base: null, manifest_blob: "x", size: 1 },
      { base: null, manifest_blob: m, size: -1 },
      { base: null, manifest_blob: m, size: 1, blobs: ["short"] },
      { base: null, manifest_blob: m, size: 1.5 },
    ]) {
      expect((await call(url, { method: "POST", token: d.access, json: body })).status, JSON.stringify(body)).toBe(400);
    }
  });

  it("concurrent commits on the same base: exactly one wins", async () => {
    const d = await enrollDevice();
    const pid = await newProfile(d);
    const m1 = await putBlob(d);
    const m2 = await putBlob(d);
    const mk = (m: string) =>
      call(`/api/profiles/${pid}/layers/common/commits`, { method: "POST", token: d.access, json: { base: null, manifest_blob: m, size: 1, blobs: [] } });
    const results = await Promise.all([mk(m1), mk(m2), mk(m1), mk(m2)]);
    const codes = results.map((r) => r.status).sort();
    expect(codes).toEqual([201, 409, 409, 409]);
    const winner = await jsonOf(results.find((r) => r.status === 201)!);
    for (const r of results.filter((r) => r.status === 409)) expect((await jsonOf(r)).head).toBe(winner.id);
    const n = await env.DB.prepare("SELECT COUNT(*) AS n FROM snapshots WHERE profile_id = ?1").bind(pid).first<{ n: number }>();
    expect(n?.n).toBe(1);
  });

  it("the web head route is gone (410) and moves nothing; the Durable Object still refuses foreign snapshots", async () => {
    const d = await enrollDevice();
    const pid = await newProfile(d);
    const s1 = (await jsonOf((await commit(d, pid, "common", null)).res)).id;
    const s2 = (await jsonOf((await commit(d, pid, "common", s1)).res)).id;
    const f1 = (await jsonOf((await commit(d, pid, "firefox", null)).res)).id;

    // it brought an old snapshot's old conflict lists back: refused whatever the body says
    for (const snapshot of [s1, f1, "0".repeat(26), "bad"]) {
      const rb = await call(`/app/api/profiles/${pid}/layers/common/head`, { method: "POST", as: USER, json: { snapshot } });
      expect(rb.status).toBe(410);
      expect((await jsonOf(rb)).error).toBe("gone");
    }
    expect((await jsonOf(await call(`/api/profiles/${pid}/layers/common/head`, { token: d.access }))).head).toBe(s2);

    // the Durable Object's own setHead (what the tests use to simulate an old server) takes an existing snapshot of that layer only
    const stub = profileStub(baseEnv(), pid);
    expect((await stub.setHead(pid, "common", s1)).status).toBe("ok");
    expect((await jsonOf(await call(`/api/profiles/${pid}/layers/common/head`, { token: d.access }))).head).toBe(s1);
    expect((await commit(d, pid, "common", s2)).res.status).toBe(409);
    expect((await commit(d, pid, "common", s1)).res.status).toBe(201);
    expect((await stub.setHead(pid, "common", f1)).status).not.toBe("ok");
  });
});

describe("cron: blob GC and retention", () => {
  const DAY = 86_400_000;

  it("deletes old unreferenced blobs, keeps referenced, recent and touched ones", async () => {
    const d = await enrollDevice();
    const pid = await newProfile(d);
    const orphan = await putBlob(d);
    const referenced = await putBlob(d);
    const recent = await putBlob(d);
    const touched = await putBlob(d);
    const manifest = await putBlob(d);
    const c = await call(`/api/profiles/${pid}/layers/common/commits`, {
      method: "POST", token: d.access, json: { base: null, manifest_blob: manifest, size: 1, blobs: [referenced] },
    });
    expect(c.status).toBe(201);
    const old = Date.now() - 2 * DAY;
    for (const id of [orphan, referenced, touched, manifest]) {
      await env.DB.prepare("UPDATE blobs SET created_at = ?1, last_seen_at = ?1 WHERE id = ?2").bind(old, id).run();
    }
    // a client checks `touched` just now: it must survive
    await call("/api/blobs/check", { method: "POST", token: d.access, json: { ids: [touched] } });

    const ctx = createExecutionContext();
    await worker.scheduled(createScheduledController(), e(), ctx);
    await waitOnExecutionContext(ctx);

    const exists = async (id: string) => (await env.BLOBS.head(`blobs/${id.slice(0, 2)}/${id}`)) !== null;
    expect(await exists(orphan)).toBe(false);
    expect(await exists(referenced)).toBe(true);
    expect(await exists(manifest)).toBe(true);
    expect(await exists(recent)).toBe(true);
    expect(await exists(touched)).toBe(true);
    const row = await env.DB.prepare("SELECT 1 AS x FROM blobs WHERE id = ?1").bind(orphan).first();
    expect(row).toBeNull();
  });

  it("retention: a profile without an account follows the default rules, and the head is never pruned", async () => {
    await env.DB.prepare("DELETE FROM retention_settings").run();
    const pid = "01RETENTIONTEST000000000000".slice(0, 26);
    const now = Date.UTC(2026, 10, 29, 12, 0, 0);
    const mk = (id: string, ageDays: number) =>
      env.DB.prepare(
        "INSERT INTO snapshots (id, profile_id, layer, device_id, created_at, size, manifest_blob) VALUES (?1, ?2, 'common', 'dev', ?3, 1, ?4)",
      ).bind(id, pid, now - ageDays * DAY, "a".repeat(64));
    // one snapshot per day for 60 days; the oldest is the head
    const stmts = Array.from({ length: 60 }, (_, i) => mk(`S-${String(i).padStart(2, "0")}`, i));
    stmts.push(env.DB.prepare("INSERT INTO layer_heads (profile_id, layer, snapshot_id, updated_at) VALUES (?1, 'common', 'S-59', ?2)").bind(pid, now));
    await env.DB.batch(stmts);
    const pruned = await pruneSnapshots(e(), now);
    const left = (await env.DB.prepare("SELECT id FROM snapshots WHERE profile_id = ?1 ORDER BY id").bind(pid).all<{ id: string }>()).results.map((r) => r.id);
    const want = selectKeep(
      Array.from({ length: 60 }, (_, i) => ({ id: `S-${String(i).padStart(2, "0")}`, created_at: now - i * DAY, head: i === 59 })),
      BUILTIN_RULES,
    );
    expect(left).toEqual([...want].sort());
    expect(left).toContain("S-59");
    expect(left).toContain("S-00");
    expect(left.length).toBeGreaterThan(14); // 10 newest + more days + weeks + months
    expect(left.length).toBeLessThan(60);
    expect(pruned).toBe(60 - left.length);
  });
});

describe("public routes", () => {
  it("/install.sh has the origin substituted and is valid sh", async () => {
    const r = await call("/install.sh");
    expect(r.status).toBe(200);
    const t = await r.text();
    expect(t.startsWith("#!/bin/sh")).toBe(true);
    expect(t).toContain("ORIGIN='http://localhost'");
    expect(t).not.toContain("@ORIGIN@");
    expect(t).toContain("foxsync-linux-");
    // no terminal step any more: service, application-menu entry and tray, then the GUI does the enrollment
    const iSvc = t.indexOf('foxsync" install-service');
    const iDesk = t.indexOf('foxsync" install-desktop');
    const iGui = t.indexOf('foxsync" gui --server "$ORIGIN"');
    expect(iSvc).toBeGreaterThan(0);
    expect(iDesk).toBeGreaterThan(iSvc);
    expect(iGui).toBeGreaterThan(iDesk);
    expect(t).toContain('foxsync" tray');
    // with no display (SSH) the terminal enroll asks for the key (recovery key or share); it reads /dev/tty so a piped script works
    expect(t).toContain('foxsync" enroll --if-needed --server "$ORIGIN" </dev/tty');
    expect(t.indexOf('foxsync" enroll --if-needed')).toBeGreaterThan(iDesk);
    expect(t).not.toContain('${'); // the script is embedded in a JS template literal
  });

  it("/install.sh embeds the release key from the agent's pubkey.pem (never from R2) and verifies the signature when it can", async () => {
    // an object in R2 must not be able to change the key the script trusts
    await env.BLOBS.put("agent/pubkey.pem", "-----BEGIN PUBLIC KEY-----\nEVIL\n-----END PUBLIC KEY-----");
    const t = await (await call("/install.sh")).text();
    expect(t).not.toContain("@PUBKEY_PEM@");
    expect(t).not.toContain("EVIL");
    expect(t).toContain(`PUBKEY='${releasePubkey()}'`);
    expect(t).toContain("openssl pkeyutl -verify -rawin");
    expect(t).toContain("/agent/manifest.json.sig");
    expect(t).not.toContain("checksum only"); // no unsigned fallback: it refuses instead
    expect(t).toContain("Refusing to install an unverified binary");
    expect(t.indexOf("verify_signature\n")).toBeLessThan(t.indexOf('sed -n \'s/.*"version"'));
    expect(t).toContain("FOXSYNC_TEST_UNAME_M");
  });

  it("injects a real key verbatim and refuses to inject anything that is not a plain PEM block", async () => {
    const pem = "-----BEGIN PUBLIC KEY-----\nMCowBQYDK2VwAyEAGb9ECWmEzf6FQbrBZ9w7lshQhqowtrbLDFw4rXAxZuE=\n-----END PUBLIC KEY-----\n";
    expect(releasePubkey("# comment\n" + pem)).toBe(pem.trim());
    expect(releasePubkey("# FOXSYNC-PLACEHOLDER-PUBKEY\n# not a key\n")).toBe("");
    const evil = "-----BEGIN PUBLIC KEY-----\n'; rm -rf ~; echo '\n-----END PUBLIC KEY-----";
    expect(releasePubkey(evil)).toBe("");
    const r = installScript("http://localhost/install.sh", "x'; id; '\n" + pem);
    expect(r.headers.get("content-type")).toContain("shellscript");
    const t = await r.text();
    expect(t).toContain(`PUBKEY='${pem.trim()}'`);
    expect(t).not.toContain("id; ");
  });

  it("the committed key file is either the marked placeholder or a PEM public key", () => {
    const k = releasePubkey();
    if (k === "") expect(pubkeyFile).toContain("FOXSYNC-PLACEHOLDER-PUBKEY");
    else expect(k).toMatch(/^-----BEGIN PUBLIC KEY-----\n/);
  });

  it("/policy serves the bundled policy", async () => {
    const p = await jsonOf(await call("/policy"));
    expect(p.version).toBe(7);
    expect(Array.isArray(p.rules)).toBe(true);
    expect(p.retention.keep_all_days).toBe(30);
  });

  it("serves agent files from R2 and rejects traversal", async () => {
    await signedRelease('{"version":"1.2.3"}');
    await env.BLOBS.put("agent/1.2.3/foxsync-linux-amd64", "BINARY");
    await env.BLOBS.put("secret.txt", "TOP SECRET");
    const m = await call("/agent/manifest.json");
    expect(m.status).toBe(200);
    expect(await m.text()).toContain("1.2.3");
    const sig = await call("/agent/manifest.json.sig");
    expect(sig.status).toBe(200);
    expect((await sig.text()).trim()).toMatch(/^[A-Za-z0-9+/=]{80,100}$/);
    expect(sig.headers.get("cache-control")).toBe("no-cache");
    expect(sig.headers.get("content-type")).toContain("text/plain");
    const f = await call("/agent/1.2.3/foxsync-linux-amd64");
    expect(f.status).toBe(200);
    expect(await f.text()).toBe("BINARY");
    expect((await call("/agent/1.2.3/missing")).status).toBe(404);
    for (const p of [
      "/agent/1.2.3/..%2f..%2fsecret.txt",
      "/agent/1.2.3/%2e%2e/secret.txt",
      "/agent/..%2fsecret.txt/x",
      "/agent/1.2.3/%2e%2e%2f%2e%2e%2fsecret.txt",
      "/agent/../secret.txt",
      "/agent/1.2.3/a%00b",
      "/agent/1.2.3/.hidden",
      "/agent/1.2.3/a/b",
      "/agent/v1/foxsync-linux-amd64",
      "/agent/1.2.3/%5c..%5csecret.txt",
    ]) {
      const r = await call(p);
      expect([400, 404], p).toContain(r.status);
      expect(await r.text(), p).not.toContain("TOP SECRET");
    }
  });

  it("/app/ is behind Access and serves the GUI with bypass; /app/ui-config.json says remote", async () => {
    const r = await call("/app/");
    expect([200, 404]).toContain(r.status); // 404 only when ui/dist was not built
    const cfg = await call("/app/ui-config.json");
    expect(cfg.status).toBe(200);
    expect((await jsonOf(cfg)).mode).toBe("remote");
  });

  it("/app/ui-config.json carries the published release version from R2, or null", async () => {
    resetPublishedVersion();
    await env.BLOBS.delete("agent/manifest.json");
    expect((await jsonOf(await call("/app/ui-config.json"))).version).toBeNull();
    resetPublishedVersion();
    await env.BLOBS.put("agent/manifest.json", JSON.stringify({ version: "0.5.0", files: {} }));
    expect((await jsonOf(await call("/app/ui-config.json"))).version).toBe("0.5.0");
    resetPublishedVersion();
    await env.BLOBS.put("agent/manifest.json", "not json");
    expect((await jsonOf(await call("/app/ui-config.json"))).version).toBeNull();
    resetPublishedVersion();
    await env.BLOBS.put("agent/manifest.json", JSON.stringify({ version: "<script>" }));
    expect((await jsonOf(await call("/app/ui-config.json"))).version).toBeNull();
    resetPublishedVersion();
    await env.BLOBS.delete("agent/manifest.json");
  });
});
