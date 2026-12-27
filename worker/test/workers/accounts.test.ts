import { env } from "cloudflare:workers";
import { createExecutionContext, createScheduledController, waitOnExecutionContext } from "cloudflare:test";
import { describe, expect, it } from "vitest";
import worker from "../../src/index";
import { ulid } from "../../src/util";
import {
  ADMIN,
  ORIGIN,
  WRAPPED,
  baseEnv,
  call,
  enrollDevice,
  ensureAccount,
  ensureKey,
  freshEmail,
  jsonOf,
  newProfile,
  putBlob,
  randHex,
  withVars,
  type Dev,
} from "./helpers";

interface Tenant {
  email: string;
  accountId: string;
  dev: Dev;
  pid: string;
  keyId: string;
  snap: string;
  manifest: string;
  blob: string;
}

/** An account with one device, one key, one profile with one snapshot and one blob. */
async function tenant(label: string): Promise<Tenant> {
  const email = freshEmail(label);
  const accountId = await ensureAccount(email, label);
  const dev = await enrollDevice(label + "-dev", email);
  const keyId = await ensureKey(dev);
  const pid = await newProfile(dev, label + "-profile");
  const blob = await putBlob(dev);
  const manifest = await putBlob(dev);
  const c = await call(`/api/profiles/${pid}/layers/common/commits`, {
    method: "POST",
    token: dev.access,
    json: { base: null, manifest_blob: manifest, size: 10, blobs: [blob] },
  });
  expect(c.status).toBe(201);
  return { email, accountId, dev, pid, keyId, snap: (await jsonOf(c)).id, manifest, blob };
}

const adminCall = (path: string, init: Parameters<typeof call>[1] = {}) => call(path, { as: ADMIN, ...init });

describe("sign-up, session and the no_account state", () => {
  it("unknown identity: session works, user routes say no_account with the sign-up state", async () => {
    const email = freshEmail("new");
    const s = await jsonOf(await call("/app/api/session", { as: email }));
    expect(s).toEqual({ email, account: null, is_admin: false, signup: "none" });
    const r = await call("/app/api/overview", { as: email });
    expect(r.status).toBe(403);
    expect(await jsonOf(r)).toEqual({ error: "no_account", signup: "none" });

    expect((await call("/app/api/signup", { method: "POST", as: email })).status).toBe(201);
    expect((await call("/app/api/signup", { method: "POST", as: email })).status).toBe(200); // idempotent
    expect((await jsonOf(await call("/app/api/overview", { as: email }))).signup).toBe("pending");
    expect((await jsonOf(await call("/app/api/session", { as: email }))).signup).toBe("pending");

    const list = await jsonOf(await adminCall("/app/api/admin/signups"));
    expect(list.signups.find((x: any) => x.email === email).status).toBe("pending");

    // deny, then the 24 h cool-down
    expect((await adminCall(`/app/api/admin/signups/${encodeURIComponent(email)}/deny`, { method: "POST" })).status).toBe(200);
    expect(await jsonOf(await call("/app/api/overview", { as: email }))).toEqual({ error: "no_account", signup: "denied" });
    const again = await call("/app/api/signup", { method: "POST", as: email });
    expect(again.status).toBe(429);
    expect((await jsonOf(again)).error).toBe("signup_cooldown");
    await env.DB.prepare("UPDATE signup_requests SET decided_at = ?1 WHERE email = ?2").bind(Date.now() - 25 * 3600_000, email).run();
    expect((await call("/app/api/signup", { method: "POST", as: email })).status).toBe(201);

    // approve into a new account
    const ap = await adminCall(`/app/api/admin/signups/${encodeURIComponent(email)}/approve`, { method: "POST", json: { name: "Fresh" } });
    expect(ap.status).toBe(201);
    const s2 = await jsonOf(await call("/app/api/session", { as: email }));
    expect(s2.account).toMatchObject({ name: "Fresh", has_key: false, disabled: false });
    expect((await call("/app/api/signup", { method: "POST", as: email })).status).toBe(409);
    // approving twice: nothing pending any more
    expect((await adminCall(`/app/api/admin/signups/${encodeURIComponent(email)}/approve`, { method: "POST", json: {} })).status).toBe(404);
  });

  it("email case does not matter; sign-ups are capped at 50 open", async () => {
    const email = freshEmail("Case");
    await call("/app/api/signup", { method: "POST", as: email.toUpperCase() });
    const row = await env.DB.prepare("SELECT status FROM signup_requests WHERE email = ?1").bind(email.toLowerCase()).first<{ status: string }>();
    expect(row?.status).toBe("pending");

    await env.DB.prepare("DELETE FROM signup_requests WHERE status = 'pending'").run();
    for (let i = 0; i < 50; i++) {
      await env.DB.prepare("INSERT INTO signup_requests (email, status, created_at) VALUES (?1, 'pending', ?2)").bind(`fill${i}@example.org`, Date.now()).run();
    }
    const over = await call("/app/api/signup", { method: "POST", as: freshEmail("late") });
    expect(over.status).toBe(429);
    expect((await jsonOf(over)).error).toBe("too_many_signups");
    await env.DB.prepare("DELETE FROM signup_requests WHERE email LIKE 'fill%@example.org'").run();
  });

  it("approving a sign-up into an existing account attaches the email", async () => {
    const a = await tenant("att");
    const email = freshEmail("second");
    await call("/app/api/signup", { method: "POST", as: email });
    const ap = await adminCall(`/app/api/admin/signups/${encodeURIComponent(email)}/approve`, { method: "POST", json: { account_id: a.accountId } });
    expect(ap.status).toBe(201);
    expect((await jsonOf(await call("/app/api/session", { as: email }))).account.id).toBe(a.accountId);
    const ov = await jsonOf(await call("/app/api/overview", { as: email }));
    expect(ov.profiles.map((p: any) => p.id)).toContain(a.pid);
    expect((await adminCall(`/app/api/admin/signups/x@example.org/approve`, { method: "POST", json: { account_id: "0".repeat(26) } })).status).toBe(404);
  });
});

describe("routes and CSRF", () => {
  it("/api/admin/* is gone, /app/api/* never falls through to the SPA", async () => {
    const d = await enrollDevice();
    for (const p of ["/api/admin/admins", "/api/admin/overview", "/api/admin/enrollments", "/api/devices/x/wrapped-key"]) {
      expect((await call(p, { token: d.access })).status, p).toBe(404);
      expect((await call(p, { method: "POST", token: d.access, json: {} })).status, p).toBeGreaterThanOrEqual(404);
    }
    const r = await call("/app/api/nope", { as: ADMIN });
    expect(r.status).toBe(404);
    expect(r.headers.get("content-type")).toContain("application/json");
    expect((await call("/app/api/profiles", { method: "PUT", as: ADMIN, json: {} })).status).toBe(405);
  });

  it("scopes do not mix: device tokens cannot use /app/api, Access identities cannot use /api", async () => {
    const d = await enrollDevice();
    // the dev bypass identity header is the only credential here; a bearer token is not a browser credential
    expect((await call("/app/api/overview", { token: d.access, as: freshEmail("nobody") })).status).toBe(403);
    expect((await call("/api/me", { as: ADMIN })).status).toBe(401);
    expect((await call("/api/overview", { as: ADMIN })).status).toBe(401);
  });

  it("mutations need a JSON content type and a same-origin signal", async () => {
    const email = freshEmail("csrf");
    const raw = (init: RequestInit & { headers?: Record<string, string> }) =>
      worker.fetch(new Request(`${ORIGIN}/app/api/signup`, { method: "POST", ...init, headers: { "x-dev-email": email, ...(init.headers ?? {}) } }), baseEnv());
    const json = { "content-type": "application/json" };
    expect((await raw({ headers: { ...json, origin: "https://evil.example" } })).status).toBe(403);
    expect((await raw({ headers: { ...json, origin: ORIGIN, "sec-fetch-site": "cross-site" } })).status).toBe(403);
    expect((await raw({ headers: { ...json, "sec-fetch-site": "same-site" } })).status).toBe(403);
    expect((await raw({ headers: { ...json } })).status).toBe(403); // no same-origin evidence at all
    expect((await raw({ headers: { origin: ORIGIN, "content-type": "text/plain" } })).status).toBe(415);
    expect((await raw({ headers: { origin: ORIGIN, "content-type": "application/x-www-form-urlencoded" }, body: "a=b" })).status).toBe(415);
    expect((await raw({ headers: { origin: ORIGIN } })).status).toBe(415);
    expect((await raw({ headers: { ...json, "sec-fetch-site": "same-origin" } })).status).toBe(201);
    // the same checks guard DELETE and PATCH
    const t = await tenant("csrf2");
    expect((await call(`/app/api/devices/${t.dev.deviceId}`, { method: "DELETE", as: t.email, headers: { origin: "https://evil.example" } })).status).toBe(403);
    expect((await call("/app/api/account", { method: "PATCH", as: t.email, body: "{}", headers: { "content-type": "text/plain" } })).status).toBe(415);
    // reads are not blocked
    expect((await call("/app/api/overview", { as: t.email, headers: { "sec-fetch-site": "none" } })).status).toBe(200);
  });
});

describe("keyring", () => {
  it("first key once, share to a sibling, hold-check, profile key ids", async () => {
    const email = freshEmail("kr");
    await ensureAccount(email);
    const a = await enrollDevice("a", email);
    const b = await enrollDevice("b", email);
    // no key: no profile can be created yet
    expect((await call("/api/profiles", { method: "POST", token: a.access, json: { name: "x" } })).status).toBe(409);
    let me = await jsonOf(await call("/api/me", { token: a.access }));
    expect(me.account.has_key).toBe(false);
    expect(me.keys).toEqual([]);

    const k1 = ulid();
    expect((await call("/api/keys", { method: "POST", token: a.access, json: { key_id: "bad", wrapped: WRAPPED } })).status).toBe(400);
    expect((await call("/api/keys", { method: "POST", token: a.access, json: { key_id: k1, wrapped: "\u0000" } })).status).toBe(400);
    expect((await call("/api/keys", { method: "POST", token: a.access, json: { key_id: k1, wrapped: WRAPPED } })).status).toBe(201);
    expect((await call("/api/keys", { method: "POST", token: b.access, json: { key_id: ulid(), wrapped: WRAPPED } })).status).toBe(409);
    expect((await call("/api/keys", { method: "POST", token: a.access, json: { key_id: k1, wrapped: WRAPPED } })).status).toBe(409);

    me = await jsonOf(await call("/api/me", { token: a.access }));
    expect(me.account).toMatchObject({ has_key: true, primary_key_id: k1, key_ids: [k1] });
    expect(me.keys).toEqual([{ key_id: k1, wrapped: WRAPPED }]);
    const meB = await jsonOf(await call("/api/me", { token: b.access }));
    expect(meB.account.has_key).toBe(true); // b must not make its own key
    expect(meB.keys).toEqual([]);

    // b is awaiting the key, the holder is not
    const aw = await jsonOf(await call("/api/devices/awaiting-key", { token: a.access }));
    expect(aw.devices.map((d: any) => d.id)).toEqual([b.deviceId]);
    expect(aw.devices[0].missing).toEqual([k1]);
    expect((await jsonOf(await call("/api/devices/awaiting-key", { token: b.access }))).devices).toEqual([]);

    // b cannot share what it does not hold; a can
    expect((await call(`/api/devices/${a.deviceId}/keys`, { method: "POST", token: b.access, json: { key_id: k1, wrapped: WRAPPED } })).status).toBe(403);
    const url = `/api/devices/${b.deviceId}/keys`;
    expect((await call(url, { method: "POST", token: a.access, json: { key_id: ulid(), wrapped: WRAPPED } })).status).toBe(403);
    expect((await call(url, { method: "POST", token: a.access, json: { key_id: k1, wrapped: WRAPPED + "b" } })).status).toBe(200);
    expect((await call(url, { method: "POST", token: a.access, json: { key_id: k1, wrapped: "again" } })).status).toBe(409);
    expect((await jsonOf(await call("/api/me", { token: b.access }))).keys).toEqual([{ key_id: k1, wrapped: WRAPPED + "b" }]);
    expect((await jsonOf(await call("/api/devices/awaiting-key", { token: a.access }))).devices).toEqual([]);

    // a second key (as after a merge) makes devices awaiting again
    const k2 = ulid();
    await env.DB.prepare("INSERT INTO account_keys (key_id, account_id, created_at) SELECT ?1, account_id, ?2 FROM devices WHERE id = ?3").bind(k2, Date.now(), a.deviceId).run();
    const aw2 = await jsonOf(await call("/api/devices/awaiting-key", { token: a.access }));
    expect(aw2.devices.map((d: any) => d.id).sort()).toEqual([b.deviceId]);
    expect(aw2.devices[0].missing).toEqual([k2]);

    // profiles: default primary, explicit key of the account, unknown key refused
    const p1 = await jsonOf(await call("/api/profiles", { method: "POST", token: a.access, json: { name: "p1" } }));
    expect(p1.key_id).toBe(k1);
    expect((await call("/api/profiles", { method: "POST", token: a.access, json: { name: "p2", key_id: k2 } })).status).toBe(201);
    expect((await call("/api/profiles", { method: "POST", token: a.access, json: { name: "p3", key_id: ulid() } })).status).toBe(400);
    const list = await jsonOf(await call("/api/profiles", { token: a.access }));
    expect(list.profiles.find((p: any) => p.id === p1.id).key_id).toBe(k1);
  });

  it("a revoked device receives no keys and cannot be a target", async () => {
    const a = await enrollDevice("a", freshEmail("rv"));
    await ensureKey(a);
    const b = await enrollDevice("b", a.email);
    await call(`/app/api/devices/${b.deviceId}`, { method: "DELETE", as: a.email });
    const me = await jsonOf(await call("/api/me", { token: a.access }));
    expect((await call(`/api/devices/${b.deviceId}/keys`, { method: "POST", token: a.access, json: { key_id: me.account.primary_key_id, wrapped: WRAPPED } })).status).toBe(404);
  });
});

describe("key endorsements", () => {
  const E1 = "ab".repeat(32);
  it("a device holding both keys uploads an endorsement; it is listed in /api/me; others and bad input are refused", async () => {
    const a = await enrollDevice("a", freshEmail("en"));
    const k1 = await ensureKey(a);
    const b = await enrollDevice("b", a.email);
    const k2 = ulid();
    await env.DB.prepare("INSERT INTO account_keys (key_id, account_id, created_at) SELECT ?1, account_id, ?2 FROM devices WHERE id = ?3").bind(k2, Date.now(), a.deviceId).run();
    const url = `/api/keys/${k2}/endorsements`;
    const put = (d: Dev, body: unknown) => call(url, { method: "POST", token: d.access, json: body });
    // a does not hold k2 yet
    expect((await put(a, { endorsed_by: k1, endorsement: E1 })).status).toBe(403);
    await env.DB.prepare("INSERT INTO device_keys (device_id, key_id, wrapped) VALUES (?1, ?2, ?3)").bind(a.deviceId, k2, WRAPPED).run();
    expect((await put(a, { endorsed_by: k1, endorsement: "short" })).status).toBe(400);
    expect((await put(a, { endorsed_by: k1, endorsement: E1.toUpperCase() })).status).toBe(400);
    expect((await put(a, { endorsed_by: "bad", endorsement: E1 })).status).toBe(400);
    expect((await put(a, { endorsed_by: k2, endorsement: E1 })).status).toBe(400);
    expect((await put(a, { endorsed_by: ulid(), endorsement: E1 })).status).toBe(403); // not a key of the account
    expect((await put(b, { endorsed_by: k1, endorsement: E1 })).status).toBe(403); // b holds neither key
    expect((await put(a, { endorsed_by: k1, endorsement: E1 })).status).toBe(201);
    let me = await jsonOf(await call("/api/me", { token: b.access }));
    expect(me.account.endorsements).toEqual([{ key_id: k2, endorsed_by: k1, endorsement: E1 }]);
    // a later upload for the same pair replaces the value
    expect((await put(a, { endorsed_by: k1, endorsement: "cd".repeat(32) })).status).toBe(201);
    me = await jsonOf(await call("/api/me", { token: a.access }));
    expect(me.account.endorsements).toEqual([{ key_id: k2, endorsed_by: k1, endorsement: "cd".repeat(32) }]);
    // another account sees none and cannot write for these keys
    const o = await enrollDevice("o", freshEmail("en-o"));
    expect((await jsonOf(await call("/api/me", { token: o.access }))).account.endorsements).toEqual([]);
    expect((await put(o, { endorsed_by: k1, endorsement: E1 })).status).toBe(403);
  });
});

describe("key self-registration (recovery-key devices)", () => {
  const VER = "ab".repeat(32);
  async function sha(v: string): Promise<string> {
    const raw = new Uint8Array(32).map((_, i) => parseInt(v.slice(2 * i, 2 * i + 2), 16));
    return [...new Uint8Array(await crypto.subtle.digest("SHA-256", raw))].map((b) => b.toString(16).padStart(2, "0")).join("");
  }
  async function setup(withVerifier = true) {
    const email = freshEmail("sr");
    await ensureAccount(email);
    const a = await enrollDevice("a", email);
    const b = await enrollDevice("b", email);
    const keyId = ulid();
    const body: Record<string, unknown> = { key_id: keyId, wrapped: WRAPPED };
    if (withVerifier) body.verifier_hash = await sha(VER);
    expect((await call("/api/keys", { method: "POST", token: a.access, json: body })).status).toBe(201);
    return { a, b, keyId };
  }
  const self = (d: Dev, kid: string, verifier: string, wrapped = WRAPPED + "self") =>
    call(`/api/keys/${kid}/self`, { method: "POST", token: d.access, json: { wrapped, verifier } });

  it("a good verifier registers the device's own copy; it then shows in /api/me and can share onward", async () => {
    const { a, b, keyId } = await setup();
    const r = await self(b, keyId, VER);
    expect(r.status).toBe(201);
    expect((await jsonOf(await call("/api/me", { token: b.access }))).keys).toEqual([{ key_id: keyId, wrapped: WRAPPED + "self" }]);
    expect((await jsonOf(await call("/api/devices/awaiting-key", { token: a.access }))).devices).toEqual([]);
    const c = await enrollDevice("c", a.email);
    expect((await call(`/api/devices/${c.deviceId}/keys`, { method: "POST", token: b.access, json: { key_id: keyId, wrapped: WRAPPED } })).status).toBe(200);
    const row = await env.DB.prepare("SELECT action, target FROM audit_log WHERE actor_email = ?1").bind("device:" + b.deviceId).first<any>();
    expect(row).toEqual({ action: "key.self_register", target: keyId });
  });

  it("a wrong verifier is refused, audited and registers nothing", async () => {
    const { b, keyId } = await setup();
    const r = await self(b, keyId, "cd".repeat(32));
    expect(r.status).toBe(403);
    expect((await jsonOf(r)).error).toBe("key_verifier_mismatch");
    expect((await jsonOf(await call("/api/me", { token: b.access }))).keys).toEqual([]);
    const n = await env.DB.prepare("SELECT COUNT(*) AS n FROM audit_log WHERE actor_email = ?1 AND action = 'key.self_denied'").bind("device:" + b.deviceId).first<any>();
    expect(n.n).toBe(1);
    // malformed verifier and wrapped
    expect((await self(b, keyId, "xyz")).status).toBe(400);
    expect((await self(b, keyId, VER, "\u0000")).status).toBe(400);
  });

  it("a key without a verifier cannot be claimed (key_verifier_missing)", async () => {
    const { b, keyId } = await setup(false);
    const r = await self(b, keyId, VER);
    expect(r.status).toBe(409);
    expect((await jsonOf(r)).error).toBe("key_verifier_missing");
    const me = await jsonOf(await call("/api/me", { token: b.access }));
    expect(me.account.unverified_key_ids).toEqual([keyId]);
  });

  it("a key of another account is not found; an unknown key too", async () => {
    const { keyId } = await setup();
    const other = await enrollDevice("o", freshEmail("sr-other"));
    expect((await self(other, keyId, VER)).status).toBe(404);
    expect((await self(other, ulid(), VER)).status).toBe(404);
  });

  it("a device that already holds the key gets 409 key_already_held", async () => {
    const { a, b, keyId } = await setup();
    expect((await self(a, keyId, VER)).status).toBe(409);
    expect((await self(b, keyId, VER)).status).toBe(201);
    const r = await self(b, keyId, VER);
    expect(r.status).toBe(409);
    expect((await jsonOf(r)).error).toBe("key_already_held");
  });

  it("a lone proposal is only a vote: a second device agreeing makes it the verifier (WS-13)", async () => {
    const { a, b, keyId } = await setup(false);
    const h = await sha(VER);
    const url = `/api/keys/${keyId}/verifier`;
    expect((await call(url, { method: "POST", token: b.access, json: { verifier_hash: h } })).status).toBe(403); // does not hold it
    expect((await call(url, { method: "POST", token: a.access, json: { verifier_hash: "nope" } })).status).toBe(400);
    const first = await jsonOf(await call(url, { method: "POST", token: a.access, json: { verifier_hash: h } }));
    expect(first.pending).toBe(true);
    // the proposer stops being asked, but the key still has no verifier: b cannot register yet
    expect((await jsonOf(await call("/api/me", { token: a.access }))).account.unverified_key_ids).toEqual([]);
    expect((await self(b, keyId, VER)).status).toBe(409);
    // a second device that holds the key agrees
    expect((await call(`/api/devices/${b.deviceId}/keys`, { method: "POST", token: a.access, json: { key_id: keyId, wrapped: WRAPPED } })).status).toBe(200);
    expect((await jsonOf(await call(url, { method: "POST", token: b.access, json: { verifier_hash: h } }))).pending).toBeUndefined();
    const again = await jsonOf(await call(url, { method: "POST", token: a.access, json: { verifier_hash: h } }));
    expect(again.unchanged).toBe(true);
    expect((await call(url, { method: "POST", token: a.access, json: { verifier_hash: "00".repeat(32) } })).status).toBe(409);
  });

  it("a key made without a verifier_hash is refused when it is malformed", async () => {
    const a = await enrollDevice("a", freshEmail("sr-bad"));
    expect((await call("/api/keys", { method: "POST", token: a.access, json: { key_id: ulid(), wrapped: WRAPPED, verifier_hash: "short" } })).status).toBe(400);
  });

  it("failed proofs are limited per device (10 per hour), then even a right verifier waits", async () => {
    const { b, keyId } = await setup();
    for (let i = 0; i < 10; i++) expect((await self(b, keyId, "cd".repeat(32))).status).toBe(403);
    const r = await self(b, keyId, "cd".repeat(32));
    expect(r.status).toBe(429);
    expect((await self(b, keyId, VER)).status).toBe(429);
  });
});

describe("isolation between accounts", () => {
  it("account A cannot see, read or write anything of account B (device API)", async () => {
    const A = await tenant("isoA");
    const B = await tenant("isoB");
    const tok = A.dev.access;
    const snapsUrl = `/api/profiles/${B.pid}/layers/common/snapshots`;

    // lists never mention B
    const profs = await jsonOf(await call("/api/profiles", { token: tok }));
    expect(profs.profiles.map((p: any) => p.id)).toEqual([A.pid]);
    const ov = await jsonOf(await call("/api/overview", { token: tok }));
    expect(ov.profiles.map((p: any) => p.id)).toEqual([A.pid]);
    expect(ov.devices.map((d: any) => d.id)).toEqual([A.dev.deviceId]);
    expect(JSON.stringify(ov)).not.toContain(B.dev.deviceId);
    expect((await jsonOf(await call("/api/devices/awaiting-key", { token: tok }))).devices).toEqual([]);

    // every route with B's ids: 404
    expect((await call(`/api/profiles/${B.pid}`, { method: "PATCH", token: tok, json: { name: "pwn" } })).status).toBe(404);
    expect((await call(`/api/profiles/${B.pid}/layers/common/head`, { token: tok })).status).toBe(404);
    expect((await call(snapsUrl, { token: tok })).status).toBe(404);
    expect((await call(`/api/snapshots/${B.snap}`, { token: tok })).status).toBe(404);
    expect((await call(`/api/devices/${B.dev.deviceId}/keys`, { method: "POST", token: tok, json: { key_id: A.keyId, wrapped: WRAPPED } })).status).toBe(404);
    const attack = await call(`/api/profiles/${B.pid}/layers/common/commits`, {
      method: "POST", token: tok, json: { base: B.snap, manifest_blob: A.manifest, size: 1, blobs: [] },
    });
    expect(attack.status).toBe(404);
    expect((await call(`/api/profiles/${B.pid}/layers/firefox/commits`, { method: "POST", token: tok, json: { base: null, manifest_blob: A.manifest, size: 1, blobs: [] } })).status).toBe(404);

    // B's data is untouched
    const bHead = await jsonOf(await call(`/api/profiles/${B.pid}/layers/common/head`, { token: B.dev.access }));
    expect(bHead.head).toBe(B.snap);
    expect((await jsonOf(await call("/api/profiles", { token: B.dev.access }))).profiles[0].name).toBe("isoB-profile");

    // blobs: not readable, reported missing, not referencable
    expect((await call(`/api/blobs/${B.blob}`, { token: tok })).status).toBe(404);
    expect((await call(`/api/blobs/${B.manifest}`, { token: tok })).status).toBe(404);
    expect((await jsonOf(await call("/api/blobs/check", { method: "POST", token: tok, json: { ids: [B.blob, A.blob] } }))).missing).toEqual([B.blob]);
    const ref = await call(`/api/profiles/${A.pid}/layers/firefox/commits`, {
      method: "POST", token: tok, json: { base: null, manifest_blob: A.manifest, size: 1, blobs: [B.blob] },
    });
    expect(ref.status).toBe(422);
    expect((await call(`/api/profiles/${A.pid}/layers/firefox/commits`, { method: "POST", token: tok, json: { base: null, manifest_blob: B.manifest, size: 1, blobs: [] } })).status).toBe(422);

    // PUT of an existing id with other bytes is refused and grants nothing; identical bytes prove possession
    const evil = await call(`/api/blobs/${B.blob}`, { method: "PUT", token: tok, body: new TextEncoder().encode("evil") });
    expect(evil.status).toBe(409);
    expect((await call(`/api/blobs/${B.blob}`, { token: tok })).status).toBe(404);
    const stored = await (await call(`/api/blobs/${B.blob}`, { token: B.dev.access })).arrayBuffer();
    expect(stored.byteLength).toBe(64);
    const same = await call(`/api/blobs/${B.blob}`, { method: "PUT", token: tok, body: new Uint8Array(stored) });
    expect(same.status).toBe(200);
    expect((await call(`/api/blobs/${B.blob}`, { token: tok })).status).toBe(200);
  });

  it("account A cannot see, read or write anything of account B (browser API)", async () => {
    const A = await tenant("uiA");
    const B = await tenant("uiB");
    const as = A.email;
    const ov = await jsonOf(await call("/app/api/overview", { as }));
    expect(ov.profiles.map((p: any) => p.id)).toEqual([A.pid]);
    expect(ov.devices.map((d: any) => d.id)).toEqual([A.dev.deviceId]);
    expect(JSON.stringify(ov)).not.toContain(B.dev.deviceId);
    expect((await jsonOf(await call("/app/api/profiles", { as }))).profiles.map((p: any) => p.id)).toEqual([A.pid]);
    expect((await jsonOf(await call("/app/api/devices", { as }))).devices.map((d: any) => d.id)).toEqual([A.dev.deviceId]);

    expect((await call(`/app/api/profiles/${B.pid}`, { method: "PATCH", as, json: { name: "x" } })).status).toBe(404);
    expect((await call(`/app/api/profiles/${B.pid}`, { method: "PATCH", as, json: { deleted: true } })).status).toBe(404);
    expect((await call(`/app/api/profiles/${B.pid}/layers/common/snapshots`, { as })).status).toBe(404);
    // a foreign snapshot id on my own profile is unknown, and a foreign `before` cursor reveals nothing
    // the head route is gone (410) for everybody: it brought old conflict lists back
    const gone = await call(`/app/api/profiles/${A.pid}/layers/common/head`, { method: "POST", as, json: { snapshot: A.snap } });
    expect(gone.status).toBe(410);
    expect((await jsonOf(gone)).error).toBe("gone");
    const page = await jsonOf(await call(`/app/api/profiles/${A.pid}/layers/common/snapshots?before=${B.snap}`, { as }));
    expect(page.snapshots).toEqual([]); // a foreign cursor is unknown: empty page, no ordering leaked
    expect((await call(`/app/api/devices/${B.dev.deviceId}`, { method: "DELETE", as })).status).toBe(404);
    expect((await call("/api/me", { token: B.dev.access })).status).toBe(200); // B's device still alive

    // a code of a pending enrollment is bound to whoever types it, and only theirs
    const start = await jsonOf(await call("/api/enroll/start", { method: "POST", json: { name: "n", pubkey: "age1" + "q".repeat(58) } }));
    expect((await call("/app/api/enrollments/approve", { method: "POST", as: B.email, json: { user_code: start.user_code } })).status).toBe(200);
    const poll = await jsonOf(await call("/api/enroll/poll", { method: "POST", json: { device_code: start.device_code } }));
    const tok = await jsonOf(await call("/api/token", { method: "POST", json: { refresh_token: poll.refresh_token } }));
    expect((await jsonOf(await call("/api/me", { token: tok.access_token }))).account.id).toBe(B.accountId);
    expect((await jsonOf(await call("/app/api/devices", { as }))).devices.map((d: any) => d.id)).not.toContain(poll.device_id);

    // B's data is intact
    expect((await jsonOf(await call("/app/api/overview", { as: B.email }))).profiles[0].name).toBe("uiB-profile");
  });

  it("admin routes are for admins only", async () => {
    const A = await tenant("nonadmin");
    const some = "0".repeat(26);
    const routes: [string, string][] = [
      ["GET", "/accounts"], ["GET", `/accounts/${some}`], ["POST", `/accounts/${some}/disable`], ["POST", `/accounts/${some}/enable`],
      ["POST", `/accounts/${some}/identities`], ["DELETE", `/accounts/${some}/identities/x@example.org`],
      ["POST", `/accounts/${some}/merge`], ["GET", "/signups"], ["POST", "/signups/x@example.org/approve"],
      ["POST", "/signups/x@example.org/deny"], ["GET", "/admins"], ["POST", "/admins"], ["DELETE", "/admins/x@example.org"],
      ["GET", "/enrollments"], ["DELETE", `/devices/${A.dev.deviceId}`], ["GET", "/audit"],
    ];
    for (const [m, p] of routes) {
      const r = await call(`/app/api/admin${p}`, { method: m, as: A.email, json: m === "GET" ? undefined : {} });
      expect(r.status, `${m} ${p}`).toBe(403);
    }
    expect((await call("/api/me", { token: A.dev.access })).status).toBe(200); // the device survived the attempt
    // an admin does not see other accounts through the user views
    const B = await tenant("adminsees");
    const ov = await jsonOf(await call("/app/api/overview", { as: ADMIN }).then((r) => (r.status === 200 ? r : call("/app/api/session", { as: ADMIN }))));
    expect(JSON.stringify(ov)).not.toContain(B.pid);
  });
});

describe("admin: accounts, identities, disable", () => {
  it("lists accounts with identities, counts and bytes; metadata of one account", async () => {
    const t = await tenant("lst");
    const list = await jsonOf(await adminCall("/app/api/admin/accounts"));
    const row = list.accounts.find((a: any) => a.id === t.accountId);
    expect(row).toMatchObject({ name: "lst", identities: [t.email], device_count: 1, profile_count: 1, primary_key_id: t.keyId });
    expect(row.bytes).toBe(128);
    expect(row.last_seen_at).toBeGreaterThan(0);
    const one = await jsonOf(await adminCall(`/app/api/admin/accounts/${t.accountId}`));
    expect(one.profiles.map((p: any) => p.id)).toEqual([t.pid]);
    expect(one.devices[0].id).toBe(t.dev.deviceId);
    expect(one.identities[0].email).toBe(t.email);
    expect(JSON.stringify(one)).not.toContain("wrapped");
    expect((await adminCall(`/app/api/admin/accounts/${"1".repeat(26)}`)).status).toBe(404);
  });

  it("attach and detach identities; the last identity stays", async () => {
    const t = await tenant("idn");
    const other = await tenant("idn2");
    const second = freshEmail("alt");
    const url = `/app/api/admin/accounts/${t.accountId}/identities`;
    expect((await adminCall(url, { method: "POST", json: { email: "nope" } })).status).toBe(400);
    expect((await adminCall(url, { method: "POST", json: { email: second.toUpperCase() } })).status).toBe(201);
    expect((await adminCall(url, { method: "POST", json: { email: second } })).status).toBe(409);
    expect((await adminCall(url, { method: "POST", json: { email: other.email } })).status).toBe(409); // belongs to another account
    expect((await jsonOf(await call("/app/api/session", { as: second }))).account.id).toBe(t.accountId);

    expect((await adminCall(`${url}/${encodeURIComponent(other.email)}`, { method: "DELETE" })).status).toBe(404); // not this account's
    expect((await adminCall(`${url}/${encodeURIComponent(second)}`, { method: "DELETE" })).status).toBe(200);
    expect((await jsonOf(await call("/app/api/session", { as: second }))).account).toBeNull();
    expect((await adminCall(`${url}/${encodeURIComponent(t.email)}`, { method: "DELETE" })).status).toBe(409);
    // two removals at once on a two-identity account: exactly one goes through
    await adminCall(url, { method: "POST", json: { email: second } });
    const rs = await Promise.all([t.email, second].map((e) => adminCall(`${url}/${encodeURIComponent(e)}`, { method: "DELETE" })));
    expect(rs.map((r) => r.status).sort()).toEqual([200, 409]);
    const n = await env.DB.prepare("SELECT COUNT(*) AS n FROM identities WHERE account_id = ?1").bind(t.accountId).first<{ n: number }>();
    expect(n?.n).toBe(1);
  });

  it("a disabled account: devices 403 everywhere, identities see the notice, enabling restores", async () => {
    const t = await tenant("dis");
    expect((await adminCall(`/app/api/admin/accounts/${t.accountId}/disable`, { method: "POST" })).status).toBe(200);
    for (const [m, p] of [["GET", "/api/me"], ["GET", "/api/profiles"], ["GET", "/api/overview"], ["POST", "/api/blobs/check"], ["GET", `/api/blobs/${t.blob}`]] as const) {
      const r = await call(p, { method: m, token: t.dev.access, json: m === "POST" ? { ids: [] } : undefined });
      expect(r.status, p).toBe(403);
      expect((await jsonOf(r)).error).toBe("account_disabled");
    }
    const tok = await call("/api/token", { method: "POST", json: { refresh_token: t.dev.refresh } });
    expect(tok.status).toBe(403);
    const s = await jsonOf(await call("/app/api/session", { as: t.email }));
    expect(s.account.disabled).toBe(true);
    const r = await call("/app/api/overview", { as: t.email });
    expect(r.status).toBe(403);
    expect((await jsonOf(r)).error).toBe("account_disabled");
    // a new enrollment cannot be approved into it either
    const start = await jsonOf(await call("/api/enroll/start", { method: "POST", json: { name: "n", pubkey: "age1" + "q".repeat(58) } }));
    expect((await call("/app/api/enrollments/approve", { method: "POST", as: t.email, json: { user_code: start.user_code } })).status).toBe(403);

    expect((await adminCall(`/app/api/admin/accounts/${t.accountId}/enable`, { method: "POST" })).status).toBe(200);
    expect((await call("/api/me", { token: t.dev.access })).status).toBe(200);
    expect((await adminCall(`/app/api/admin/accounts/${"1".repeat(26)}/disable`, { method: "POST" })).status).toBe(404);
  });

  it("admin revokes any device", async () => {
    const t = await tenant("rev");
    expect((await adminCall(`/app/api/admin/devices/${t.dev.deviceId}`, { method: "DELETE" })).status).toBe(200);
    expect((await call("/api/me", { token: t.dev.access })).status).toBe(401);
    expect((await adminCall(`/app/api/admin/devices/${t.dev.deviceId}`, { method: "DELETE" })).status).toBe(404);
  });

  it("account rename by the owner", async () => {
    const t = await tenant("ren");
    expect((await call("/app/api/account", { method: "PATCH", as: t.email, json: { name: "Work" } })).status).toBe(200);
    expect((await jsonOf(await call("/app/api/session", { as: t.email }))).account.name).toBe("Work");
    expect((await call("/app/api/account", { method: "PATCH", as: t.email, json: { name: "" } })).status).toBe(400);
  });
});

describe("admin: admins and the audit log", () => {
  it("lists bootstrap admins as non-removable; add/remove DB admins", async () => {
    const list = await jsonOf(await adminCall("/app/api/admin/admins"));
    expect(list.admins.filter((a: any) => a.bootstrap).map((a: any) => a.email).sort()).toEqual(["boot2@example.org", "boot@example.org"]);
    expect(list.admins.every((a: any) => !a.bootstrap || a.removable === false)).toBe(true);

    const helper = freshEmail("adm");
    expect((await adminCall("/app/api/admin/admins", { method: "POST", json: { email: helper } })).status).toBe(201);
    expect((await adminCall("/app/api/admin/admins", { method: "POST", json: { email: helper } })).status).toBe(200);
    expect((await jsonOf(await call("/app/api/session", { as: helper }))).is_admin).toBe(true);
    expect((await call("/app/api/admin/accounts", { as: helper })).status).toBe(200);

    expect((await adminCall("/app/api/admin/admins/boot%40example.org", { method: "DELETE" })).status).toBe(409);
    expect((await adminCall(`/app/api/admin/admins/${encodeURIComponent(helper)}`, { method: "DELETE" })).status).toBe(200);
    expect((await jsonOf(await call("/app/api/session", { as: helper }))).is_admin).toBe(false);
    expect((await adminCall(`/app/api/admin/admins/${encodeURIComponent(helper)}`, { method: "DELETE" })).status).toBe(404);
  });

  it("the last DB admin cannot be removed when no bootstrap admin exists", async () => {
    await env.DB.prepare("DELETE FROM admins").run();
    const only = freshEmail("only");
    const e = withVars({ BOOTSTRAP_ADMINS: "" });
    await env.DB.prepare("INSERT INTO admins (email, added_by, added_at) VALUES (?1, 'test', ?2)").bind(only, Date.now()).run();
    const r = await call(`/app/api/admin/admins/${encodeURIComponent(only)}`, { method: "DELETE", as: only }, e);
    expect(r.status).toBe(409);
    expect((await jsonOf(r)).error).toBe("last_admin");
    // with two, one may go; the remaining one is then protected again
    const second = freshEmail("two");
    await call("/app/api/admin/admins", { method: "POST", as: only, json: { email: second } }, e);
    const rs = await Promise.all([only, second].map((x) => call(`/app/api/admin/admins/${encodeURIComponent(x)}`, { method: "DELETE", as: only }, e)));
    expect(rs.map((x) => x.status).sort()).toEqual([200, 409]);
    const left = await env.DB.prepare("SELECT COUNT(*) AS n FROM admins").first<{ n: number }>();
    expect(left?.n).toBe(1);
    // ...but with a bootstrap admin configured the last DB admin may go
    const remaining = (await env.DB.prepare("SELECT email FROM admins").first<{ email: string }>())!.email;
    expect((await adminCall(`/app/api/admin/admins/${encodeURIComponent(remaining)}`, { method: "DELETE" })).status).toBe(200);
  });

  it("every admin mutation is audited, newest first, paged", async () => {
    await env.DB.prepare("DELETE FROM audit_log").run();
    const a = await tenant("aud1");
    const b = await tenant("aud2");
    const alt = freshEmail("aud");
    await adminCall(`/app/api/admin/accounts/${a.accountId}/identities`, { method: "POST", json: { email: alt } });
    await adminCall(`/app/api/admin/accounts/${a.accountId}/identities/${encodeURIComponent(alt)}`, { method: "DELETE" });
    await adminCall(`/app/api/admin/accounts/${a.accountId}/disable`, { method: "POST" });
    await adminCall(`/app/api/admin/accounts/${a.accountId}/enable`, { method: "POST" });
    await adminCall(`/app/api/admin/devices/${b.dev.deviceId}`, { method: "DELETE" });
    await adminCall("/app/api/admin/admins", { method: "POST", json: { email: alt } });
    await adminCall(`/app/api/admin/admins/${encodeURIComponent(alt)}`, { method: "DELETE" });
    await adminCall(`/app/api/admin/accounts/${a.accountId}/merge`, { method: "POST", json: { source: b.accountId } });
    const x = freshEmail("aud");
    await call("/app/api/signup", { method: "POST", as: x });
    await adminCall(`/app/api/admin/signups/${encodeURIComponent(x)}/deny`, { method: "POST" });

    const all = await jsonOf(await adminCall("/app/api/admin/audit?limit=200"));
    const actions = all.entries.map((e: any) => e.action);
    for (const want of ["signup.approve", "identity.attach", "identity.detach", "account.disable", "account.enable", "device.revoke", "admin.add", "admin.remove", "account.merge", "signup.deny", "enrollment.approve"]) {
      expect(actions, want).toContain(want);
    }
    expect(all.entries.every((e: any) => e.actor_email.includes("@"))).toBe(true);
    const merge = all.entries.find((e: any) => e.action === "account.merge");
    expect(merge).toMatchObject({ target: a.accountId, actor_email: ADMIN });
    expect(merge.detail.source).toBe(b.accountId);
    const ids = all.entries.map((e: any) => e.id);
    expect([...ids].sort().reverse()).toEqual(ids);
    expect(JSON.stringify(all)).not.toContain(WRAPPED);

    const p1 = await jsonOf(await adminCall("/app/api/admin/audit?limit=3"));
    expect(p1.entries).toHaveLength(3);
    const p2 = await jsonOf(await adminCall(`/app/api/admin/audit?limit=3&before=${p1.next_before}`));
    expect(p2.entries[0].id < p1.entries[2].id).toBe(true);
    expect((await adminCall("/app/api/admin/audit?limit=x")).status).toBe(400);
  });
});

describe("account merge", () => {
  it("moves identities, devices, profiles, keys and blobs; renames clashing profiles; keeps A's primary key", async () => {
    const A = await tenant("mergeA");
    const B = await tenant("mergeB");
    // same profile name on both sides
    await call(`/app/api/profiles/${B.pid}`, { method: "PATCH", as: B.email, json: { name: "mergeA-profile" } });
    const target = A.accountId;

    expect((await adminCall(`/app/api/admin/accounts/${target}/merge`, { method: "POST", json: { source: target } })).status).toBe(400);
    expect((await adminCall(`/app/api/admin/accounts/${target}/merge`, { method: "POST", json: { source: "1".repeat(26) } })).status).toBe(404);
    expect((await adminCall(`/app/api/admin/accounts/${"1".repeat(26)}/merge`, { method: "POST", json: { source: B.accountId } })).status).toBe(404);
    expect((await adminCall(`/app/api/admin/accounts/${target}/merge`, { method: "POST", json: { source: "bad" } })).status).toBe(400);

    const r = await adminCall(`/app/api/admin/accounts/${target}/merge`, { method: "POST", json: { source: B.accountId } });
    expect(r.status).toBe(200);
    expect((await jsonOf(r)).merged).toEqual({ identities: 1, devices: 1, profiles: 1 });

    // source is gone, its identity and device now belong to the target
    expect((await adminCall(`/app/api/admin/accounts/${B.accountId}`)).status).toBe(404);
    const s = await jsonOf(await call("/app/api/session", { as: B.email }));
    expect(s.account).toMatchObject({ id: target, primary_key_id: A.keyId });
    const me = await jsonOf(await call("/api/me", { token: B.dev.access }));
    expect(me.account.id).toBe(target);
    expect(me.account.key_ids.sort()).toEqual([A.keyId, B.keyId].sort());
    expect(me.keys.map((k: any) => k.key_id)).toEqual([B.keyId]); // B's device still lacks A's key

    const ov = await jsonOf(await call("/app/api/overview", { as: A.email }));
    expect(ov.profiles.map((p: any) => p.name).sort()).toEqual(["mergeA-profile", "mergeA-profile (merged)"]);
    const moved = ov.profiles.find((p: any) => p.id === B.pid);
    expect(moved.key_id).toBe(B.keyId); // a profile keeps its key for life
    expect(moved.layers.common.head).toBe(B.snap);
    expect(ov.devices.map((d: any) => d.id).sort()).toEqual([A.dev.deviceId, B.dev.deviceId].sort());

    // snapshots and blobs came along; the old device reads its own blob with its old token
    expect((await call(`/api/snapshots/${B.snap}`, { token: A.dev.access })).status).toBe(200);
    expect((await call(`/api/blobs/${B.blob}`, { token: A.dev.access })).status).toBe(200);
    expect((await call(`/api/blobs/${A.blob}`, { token: B.dev.access })).status).toBe(200);
    const left = await env.DB.prepare("SELECT COUNT(*) AS n FROM blob_owners WHERE account_id = ?1").bind(B.accountId).first<{ n: number }>();
    expect(left?.n).toBe(0);

    // both devices are now awaiting the other's key, to be shared as usual
    const aw = await jsonOf(await call("/api/devices/awaiting-key", { token: A.dev.access }));
    expect(aw.devices.map((d: any) => d.id)).toEqual([B.dev.deviceId]);
    expect(aw.devices[0].missing).toEqual([A.keyId]);
    expect((await call(`/api/devices/${B.dev.deviceId}/keys`, { method: "POST", token: A.dev.access, json: { key_id: A.keyId, wrapped: WRAPPED } })).status).toBe(200);
    // and the account can now continue committing on the moved profile
    const m = await putBlob(B.dev);
    expect((await call(`/api/profiles/${B.pid}/layers/common/commits`, { method: "POST", token: B.dev.access, json: { base: B.snap, manifest_blob: m, size: 1, blobs: [] } })).status).toBe(201);
  });

  it("a target without a key adopts the source's primary key", async () => {
    const t = freshEmail("nokey");
    const target = await ensureAccount(t);
    const B = await tenant("keyed");
    expect((await adminCall(`/app/api/admin/accounts/${target}/merge`, { method: "POST", json: { source: B.accountId } })).status).toBe(200);
    expect((await jsonOf(await call("/app/api/session", { as: t }))).account.primary_key_id).toBe(B.keyId);
  });

  it("concurrent merges of the same source: exactly one wins and nothing is left dangling", async () => {
    const T1 = await tenant("racT1");
    const T2 = await tenant("racT2");
    const S = await tenant("racS");
    const rs = await Promise.all([
      adminCall(`/app/api/admin/accounts/${T1.accountId}/merge`, { method: "POST", json: { source: S.accountId } }),
      adminCall(`/app/api/admin/accounts/${T2.accountId}/merge`, { method: "POST", json: { source: S.accountId } }),
    ]);
    const codes = rs.map((r) => r.status).sort();
    expect(codes[0]).toBe(200);
    expect([404, 409]).toContain(codes[1]);
    const winner = rs[0]!.status === 200 ? T1.accountId : T2.accountId;
    const me = await jsonOf(await call("/api/me", { token: S.dev.access }));
    expect(me.account.id).toBe(winner);
    const orphans = await env.DB.prepare(
      `SELECT (SELECT COUNT(*) FROM devices WHERE account_id NOT IN (SELECT id FROM accounts)) +
              (SELECT COUNT(*) FROM profiles WHERE account_id NOT IN (SELECT id FROM accounts)) +
              (SELECT COUNT(*) FROM identities WHERE account_id NOT IN (SELECT id FROM accounts)) +
              (SELECT COUNT(*) FROM account_keys WHERE account_id NOT IN (SELECT id FROM accounts)) AS n`,
    ).first<{ n: number }>();
    expect(orphans?.n).toBe(0);
  });
});

describe("cron with accounts", () => {
  it("deletes unreferenced blobs and their ownership rows, keeps referenced blobs of every account", async () => {
    const A = await tenant("gcA");
    const B = await tenant("gcB");
    const orphanA = await putBlob(A.dev);
    const orphanB = await putBlob(B.dev);
    const old = Date.now() - 3 * 86_400_000;
    for (const id of [orphanA, orphanB, A.blob, B.blob, A.manifest, B.manifest]) {
      await env.DB.prepare("UPDATE blobs SET created_at = ?1, last_seen_at = ?1 WHERE id = ?2").bind(old, id).run();
    }
    // ownership rows of a merged-away account are swept too
    await env.DB.prepare("INSERT INTO blob_owners (account_id, blob_id) VALUES (?1, ?2)").bind(ulid(), A.blob).run();

    const ctx = createExecutionContext();
    await worker.scheduled(createScheduledController(), baseEnv(), ctx);
    await waitOnExecutionContext(ctx);

    const has = async (id: string) => (await env.BLOBS.head(`blobs/${id.slice(0, 2)}/${id}`)) !== null;
    expect(await has(orphanA)).toBe(false);
    expect(await has(orphanB)).toBe(false);
    for (const id of [A.blob, B.blob, A.manifest, B.manifest]) expect(await has(id), id).toBe(true);
    const owners = await env.DB.prepare("SELECT COUNT(*) AS n FROM blob_owners WHERE blob_id IN (?1, ?2)").bind(orphanA, orphanB).first<{ n: number }>();
    expect(owners?.n).toBe(0);
    const ghost = await env.DB.prepare("SELECT COUNT(*) AS n FROM blob_owners WHERE account_id NOT IN (SELECT id FROM accounts)").first<{ n: number }>();
    expect(ghost?.n).toBe(0);
    expect((await call(`/api/blobs/${A.blob}`, { token: A.dev.access })).status).toBe(200);
  });
});

describe("batch guard", () => {
  it("a failed guard rolls the whole batch back and surfaces as 409 conflict_retry", async () => {
    const { guard, guardedBatch } = await import("../../src/util");
    const id = ulid();
    await expect(
      guardedBatch(baseEnv(), [
        env.DB.prepare("INSERT INTO admins (email, added_by, added_at) VALUES (?1, 'x', 1)").bind(`${id}@example.org`),
        guard(baseEnv(), "1 = 0"),
      ]),
    ).rejects.toMatchObject({ status: 409, code: "conflict_retry" });
    expect(await env.DB.prepare("SELECT 1 AS x FROM admins WHERE email = ?1").bind(`${id}@example.org`).first()).toBeNull();
    const ok = await guardedBatch(baseEnv(), [guard(baseEnv(), "1 = 1")]);
    expect(ok).toHaveLength(1);
  });
});

describe("profile audit (0.10.0)", () => {
  it("rename, delete and undelete from the GUI are audited with the actor, target and previous values", async () => {
    const t = await tenant("paud");
    const patch = (json: unknown) => call(`/app/api/profiles/${t.pid}`, { method: "PATCH", as: t.email, json });
    const rows = async () =>
      (await env.DB.prepare("SELECT actor_email, action, target, detail FROM audit_log WHERE target = ?1 ORDER BY id").bind(t.pid).all<any>()).results.map(
        (r) => ({ ...r, detail: JSON.parse(r.detail) }),
      );
    expect((await patch({ name: "Renamed" })).status).toBe(200);
    expect((await patch({ deleted: true })).status).toBe(200);
    // repeating a delete changes nothing and logs nothing
    expect((await patch({ deleted: true })).status).toBe(200);
    expect((await patch({ deleted: false })).status).toBe(200);
    expect((await patch({ name: "Renamed" })).status).toBe(200);
    const r = await rows();
    expect(r.map((x) => x.action)).toEqual(["profile.rename", "profile.delete", "profile.undelete"]);
    expect(r.every((x) => x.actor_email === t.email && x.target === t.pid)).toBe(true);
    expect(r[0].detail).toEqual({ name: "Renamed", previous_name: "paud-profile" });
    expect(r[1].detail.name).toBe("Renamed");
    expect(r[1].detail.previous_deleted_at).toBeNull();
    expect(typeof r[2].detail.previous_deleted_at).toBe("number");
    // a foreign request writes nothing
    const other = await tenant("paud2");
    expect((await call(`/app/api/profiles/${t.pid}`, { method: "PATCH", as: other.email, json: { deleted: true } })).status).toBe(404);
    expect((await rows()).length).toBe(3);
  });
});

describe("an administrator puts a name right", () => {
  const patch = (id: string, json: unknown, as = ADMIN) => call(`/app/api/admin/accounts/${id}`, { method: "PATCH", as, json });
  const name = async (id: string) => (await env.DB.prepare("SELECT name FROM accounts WHERE id = ?1").bind(id).first<{ name: string }>())!.name;

  it("renames any account, writes the line, and refuses everybody and everything else", async () => {
    const email = freshEmail("noname");
    const id = await ensureAccount(email);
    expect((await patch(id, { name: "  Kari Example " })).status).toBe(200);
    expect(await name(id)).toBe("Kari Example");
    const line = await env.DB.prepare("SELECT actor_email, target FROM audit_log WHERE action = 'account.rename' AND target = ?1").bind(id).first();
    expect(line).toEqual({ actor_email: ADMIN, target: id });
    expect((await patch(id, { name: "Mine" }, email)).status).toBe(403);
    for (const bad of [{}, { name: "" }, { name: 5 }, { name: "a".repeat(65) }]) expect((await patch(id, bad)).status, JSON.stringify(bad)).toBe(400);
    expect((await patch(ulid(), { name: "Nobody" })).status).toBe(404);
    expect((await patch("not-an-id", { name: "Nobody" })).status).toBe(400);
    expect(await name(id)).toBe("Kari Example");
  });
});

describe("one account says whether it is the asking administrator's own", () => {
  it("is true for one's own and false for anybody else's", async () => {
    const mine = await ensureAccount(ADMIN);
    const other = await ensureAccount(freshEmail("other"));
    const own = async (id: string) => (await (await call(`/app/api/admin/accounts/${id}`, { as: ADMIN })).json<{ own_account: boolean }>()).own_account;
    expect([await own(mine), await own(other)]).toEqual([true, false]);
  });
});
