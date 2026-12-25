import { env } from "cloudflare:workers";
import { afterEach, describe, expect, it, vi } from "vitest";
import { resetAccessCache } from "../../src/access";
import { setReleasePubkeyForTests } from "../../src/agent";
import { ipBuckets, resetIpSalt } from "../../src/enroll";
import { APP_CSP, PLAIN_CSP, sha256hex } from "../../src/util";
import { ADMIN, PUBKEY, USER, baseEnv, call, enrollDevice, ensureAccount, freshEmail, jsonOf, newProfile, signedRelease, withVars } from "./helpers";

afterEach(() => {
  vi.restoreAllMocks();
  setReleasePubkeyForTests(null);
  resetAccessCache();
});

const bind = (sql: string, ...v: unknown[]) => env.DB.prepare(sql).bind(...v);

describe("WS-1: the Worker verifies the release manifest before serving agent files", () => {
  it("serves a correctly signed manifest, signature and binary", async () => {
    await signedRelease('{"version":"1.2.3","files":{}}');
    await env.BLOBS.put("agent/1.2.3/foxsync-linux-amd64", "BIN");
    expect((await call("/agent/manifest.json")).status).toBe(200);
    expect((await call("/agent/manifest.json.sig")).status).toBe(200);
    expect(await (await call("/agent/1.2.3/foxsync-linux-amd64")).text()).toBe("BIN");
  });

  it("refuses everything when the manifest was tampered with after signing", async () => {
    await signedRelease('{"version":"1.2.3","files":{}}');
    await env.BLOBS.put("agent/1.2.3/foxsync-linux-amd64", "BIN");
    await env.BLOBS.put("agent/manifest.json", '{"version":"1.2.3","files":{"x":{"sha256":"00"}}}');
    for (const p of ["/agent/manifest.json", "/agent/manifest.json.sig", "/agent/1.2.3/foxsync-linux-amd64"]) {
      const r = await call(p);
      expect(r.status, p).toBe(503);
      expect((await jsonOf(r)).error).toBe("release_unverified");
    }
  });

  it("refuses when the signature is missing, malformed, or made by another key", async () => {
    const pair = await signedRelease('{"version":"1.2.3"}');
    await env.BLOBS.put("agent/1.2.3/f", "B");
    await env.BLOBS.delete("agent/manifest.json.sig");
    expect((await call("/agent/manifest.json")).status).toBe(503);
    await env.BLOBS.put("agent/manifest.json.sig", "not base64 !!\n");
    setReleasePubkeyForTests(null); // re-key below
    void pair;
    const other = await signedRelease('{"version":"1.2.3"}'); // signed + trusted
    await env.BLOBS.put("agent/manifest.json.sig", "A".repeat(86) + "==\n");
    expect((await call("/agent/1.2.3/f")).status).toBe(503);
    void other;
  });

  it("refuses when the Worker has no usable release key (no bypass)", async () => {
    await signedRelease('{"version":"1.2.3"}');
    setReleasePubkeyForTests("");
    // an empty key verifies nothing
    expect((await call("/agent/manifest.json")).status).toBe(503);
    const bad = withVars({});
    const e = new Proxy(bad, { get: (t, k) => (k === "RELEASE_PUBKEY" ? "garbage" : Reflect.get(t, k)) });
    expect((await call("/agent/manifest.json", {}, e as any)).status).toBe(503);
  });
});

describe("WS-6: security headers", () => {
  it("the GUI, API, install script and agent routes carry CSP, frame and sniffing protection", async () => {
    const gui = await call("/app/");
    expect(gui.headers.get("content-security-policy")).toBe(APP_CSP);
    expect(APP_CSP).toContain("frame-ancestors 'none'");
    expect(APP_CSP).toContain("script-src 'self'");
    expect(APP_CSP).not.toMatch(/script-src[^;]*unsafe/);
    for (const r of [gui, await call("/app/ui-config.json"), await call("/app/api/session", { as: USER }), await call("/install.sh"), await call("/policy"), await call("/agent/manifest.json")]) {
      expect(r.headers.get("x-frame-options")).toBe("DENY");
      expect(r.headers.get("x-content-type-options")).toBe("nosniff");
      expect(r.headers.get("referrer-policy")).toBe("no-referrer");
      expect(r.headers.get("content-security-policy")).toBeTruthy();
    }
    expect((await call("/app/api/session", { as: USER })).headers.get("content-security-policy")).toBe(PLAIN_CSP);
    expect((await call("/install.sh")).headers.get("content-security-policy")).toBe(PLAIN_CSP);
    // error responses too
    expect((await call("/nope")).headers.get("x-frame-options")).toBe("DENY");
  });
});

describe("WS-7: body size caps", () => {
  it("the variants upload refuses an oversized body", async () => {
    const d = await enrollDevice();
    const big = JSON.stringify([{ pad: "x".repeat(300 * 1024) }]);
    const r = await call("/api/devices/me/variants", { method: "PUT", token: d.access, headers: { "content-type": "application/json" }, body: big });
    expect(r.status).toBe(413);
    // a chunked body with no content-length is capped while streaming too
    const stream = new ReadableStream({
      start(c) {
        c.enqueue(new TextEncoder().encode("[" + " ".repeat(300 * 1024) + "]"));
        c.close();
      },
    });
    const r2 = await call("/api/devices/me/variants", { method: "PUT", token: d.access, headers: { "content-type": "application/json" }, body: stream, duplex: "half" } as any);
    expect(r2.status).toBe(413);
    expect((await call("/api/devices/me/variants", { method: "PUT", token: d.access, json: [] })).status).toBe(200);
  });
});

describe("WS-8: malformed JWT signature", () => {
  it("is a 401, not a 500", async () => {
    resetAccessCache();
    const TEAM = "team.example.org";
    const pair = (await crypto.subtle.generateKey(
      { name: "RSASSA-PKCS1-v1_5", modulusLength: 2048, publicExponent: new Uint8Array([1, 0, 1]), hash: "SHA-256" },
      true,
      ["sign", "verify"],
    )) as CryptoKeyPair;
    const jwk = (await crypto.subtle.exportKey("jwk", pair.publicKey)) as JsonWebKey;
    vi.spyOn(globalThis, "fetch").mockImplementation(async () => new Response(JSON.stringify({ keys: [{ kid: "k1", kty: "RSA", n: jwk.n, e: jwk.e }] })));
    const enc = (o: unknown) => btoa(JSON.stringify(o)).replace(/=+$/, "").replace(/\+/g, "-").replace(/\//g, "_");
    const jwt = `${enc({ alg: "RS256", kid: "k1" })}.${enc({ email: "a@example.org" })}.A`; // signature length 1 mod 4
    const r = await call("/app/api/session", { headers: { "Cf-Access-Jwt-Assertion": jwt } }, withVars({ DEV_BYPASS_ACCESS: "false", ACCESS_TEAM_DOMAIN: TEAM, ACCESS_AUD: "aud" }));
    expect(r.status).toBe(401);
  });
});

describe("WS-9: refresh-token retry and reuse", () => {
  const exchange = (rt: string) => call("/api/token", { method: "POST", json: { refresh_token: rt } });

  it("the just-rotated token works again within the window, and the earlier child dies", async () => {
    const d = await enrollDevice();
    const r1 = d.refresh;
    const t2 = await jsonOf(await exchange(r1)); // the response "got lost"
    const again = await exchange(r1);
    expect(again.status).toBe(200);
    const t3 = await jsonOf(again);
    expect(t3.refresh_token).not.toBe(t2.refresh_token);
    expect((await call("/api/me", { token: t3.access_token })).status).toBe(200);
    // the earlier child is invalid, but that is not treated as theft here: it simply is not found
    expect((await exchange(t2.refresh_token)).status).toBe(401);
    // the device lives on with the newest pair
    expect((await exchange(t3.refresh_token)).status).toBe(200);
    const dev = await bind("SELECT revoked_at FROM devices WHERE id = ?1", d.deviceId).first<{ revoked_at: number | null }>();
    expect(dev?.revoked_at).toBeNull();
  });

  const liveTokens = async (deviceId: string) =>
    (await bind("SELECT COUNT(*) AS n FROM refresh_tokens WHERE device_id = ?1 AND used_at IS NULL", deviceId).first<{ n: number }>())!.n;
  const revokedAt = async (deviceId: string) =>
    (await bind("SELECT revoked_at FROM devices WHERE id = ?1", deviceId).first<{ revoked_at: number | null }>())!.revoked_at;
  const age = async (rt: string, ms: number) =>
    bind("UPDATE refresh_tokens SET used_at = ?1 WHERE token_hash = ?2", Date.now() - ms, await sha256hex(rt)).run();

  it("a lost answer can be asked for again and again while no successor was used; one token is live", async () => {
    const d = await enrollDevice();
    await exchange(d.refresh);
    await age(d.refresh, 61_000); // the agent gives up after 60 s, so a retry is always later than that
    expect((await exchange(d.refresh)).status).toBe(200);
    const t = await jsonOf(await exchange(d.refresh));
    expect(await liveTokens(d.deviceId)).toBe(1);
    expect((await exchange(t.refresh_token)).status).toBe(200);
    expect(await revokedAt(d.deviceId)).toBeNull();
    // the successor was used: the old token is reuse from now on
    const r = await exchange(d.refresh);
    expect((await jsonOf(r)).error).toBe("token_reuse_detected");
    expect(await revokedAt(d.deviceId)).toBeGreaterThan(0);
  });

  it("reuse after the window revokes", async () => {
    const d = await enrollDevice();
    await exchange(d.refresh);
    await age(d.refresh, 25 * 3600_000);
    const r = await exchange(d.refresh);
    expect(r.status).toBe(401);
    expect((await jsonOf(r)).error).toBe("token_reuse_detected");
    expect(await revokedAt(d.deviceId)).toBeGreaterThan(0);
  });

  it("two retries at once: both answered, one successor stays live, the device stays", async () => {
    const d = await enrollDevice();
    await exchange(d.refresh);
    const rs = await Promise.all([exchange(d.refresh), exchange(d.refresh)]);
    expect(rs.map((r) => r.status)).toEqual([200, 200]);
    expect(await liveTokens(d.deviceId)).toBe(1);
    const two = await Promise.all(rs.map((r) => jsonOf(r)));
    const after = [];
    for (const t of two) {
      const h = await sha256hex(t.refresh_token);
      after.push({ t, live: !!(await bind("SELECT 1 FROM refresh_tokens WHERE token_hash = ?1 AND used_at IS NULL", h).first()) });
    }
    const [stale, live] = [after.find((x) => !x.live)!.t, after.find((x) => x.live)!.t];
    expect((await jsonOf(await exchange(stale.refresh_token))).error).toBe("invalid_refresh_token");
    expect((await exchange(live.refresh_token)).status).toBe(200);
    expect(await revokedAt(d.deviceId)).toBeNull();
  });

  it("two first exchanges at once are a retry, not theft", async () => {
    const d = await enrollDevice();
    const rs = await Promise.all([exchange(d.refresh), exchange(d.refresh)]);
    expect(rs.map((r) => r.status)).toEqual([200, 200]);
    expect(await liveTokens(d.deviceId)).toBe(1);
    expect(await revokedAt(d.deviceId)).toBeNull();
  });

  it("a replaced successor shows up after its replacement was used: two parties, revoked", async () => {
    const d = await enrollDevice();
    const first = await jsonOf(await exchange(d.refresh));
    const second = await jsonOf(await exchange(d.refresh));
    const third = await jsonOf(await exchange(d.refresh));
    expect((await exchange(third.refresh_token)).status).toBe(200);
    expect((await jsonOf(await exchange(first.refresh_token))).error).toBe("token_reuse_detected");
    expect((await exchange(second.refresh_token)).status).toBe(401);
    expect(await revokedAt(d.deviceId)).toBeGreaterThan(0);
  });

  it("a failed write leaves the old token unused (both writes are one batch)", async () => {
    const d = await enrollDevice();
    const real = baseEnv();
    const DB = new Proxy(real.DB, {
      get: (t, k) => (k === "batch" ? async () => Promise.reject(new Error("stopped")) : (Reflect.get(t, k) as Function).bind(t)),
    });
    const broken = new Proxy(real, { get: (t, k) => (k === "DB" ? DB : Reflect.get(t, k)) });
    expect((await call("/api/token", { method: "POST", json: { refresh_token: d.refresh } }, broken)).status).toBe(500);
    const row = await bind("SELECT used_at FROM refresh_tokens WHERE token_hash = ?1", await sha256hex(d.refresh)).first<{ used_at: number | null }>();
    expect(row?.used_at).toBeNull();
    expect((await exchange(d.refresh)).status).toBe(200);
    expect(await revokedAt(d.deviceId)).toBeNull();
  });

  it("reuse within the window revokes when the child was already used (the agent did get the response)", async () => {
    const d = await enrollDevice();
    const t2 = await jsonOf(await exchange(d.refresh));
    expect((await exchange(t2.refresh_token)).status).toBe(200); // the child moved on
    const r = await exchange(d.refresh);
    expect(r.status).toBe(401);
    expect((await jsonOf(r)).error).toBe("token_reuse_detected");
  });
});

describe("lost answer to the last enrollment step", () => {
  const approved = async () => {
    await ensureAccount(USER);
    const start = await jsonOf(await call("/api/enroll/start", { method: "POST", json: { name: "laptop", pubkey: PUBKEY } }));
    expect((await call("/app/api/enrollments/approve", { method: "POST", as: USER, json: { user_code: start.user_code } })).status).toBe(200);
    return start.device_code as string;
  };
  const poll = (dc: string) => call("/api/enroll/poll", { method: "POST", json: { device_code: dc } });
  const exchange = (rt: string) => call("/api/token", { method: "POST", json: { refresh_token: rt } });
  const age = async (deviceId: string, ms: number) => bind("UPDATE refresh_tokens SET created_at = created_at - ?1 WHERE device_id = ?2", ms, deviceId).run();

  it("is delivered again while unused, and only one token works", async () => {
    const dc = await approved();
    const first = await jsonOf(await poll(dc));
    const again = await poll(dc);
    expect(again.status).toBe(200);
    const second = await jsonOf(again);
    expect(second.device_id).toBe(first.device_id);
    expect(second.refresh_token).not.toBe(first.refresh_token);
    expect((await exchange(first.refresh_token)).status).toBe(401);
    expect((await exchange(second.refresh_token)).status).toBe(200);
    expect((await poll(dc)).status).toBe(410); // used: no more
    expect((await poll("fsd_" + "A".repeat(43))).status).toBe(404); // without the device code: nothing
  });

  it("not after a minute, and asking again does not extend it", async () => {
    const dc = await approved();
    const first = await jsonOf(await poll(dc));
    await age(first.device_id, 50_000);
    expect((await poll(dc)).status).toBe(200);
    await age(first.device_id, 11_000);
    expect((await poll(dc)).status).toBe(410);
  });

  it("two polls at once are both answered and leave one live token", async () => {
    const dc = await approved();
    const rs = await Promise.all([poll(dc), poll(dc)]);
    expect(rs.map((r) => r.status)).toEqual([200, 200]);
    const id = (await jsonOf(rs[0]!)).device_id;
    const n = await bind("SELECT COUNT(*) AS n FROM refresh_tokens WHERE device_id = ?1 AND used_at IS NULL", id).first<{ n: number }>();
    expect(n?.n).toBe(1);
  });
});

describe("WS-4 / WS-10: enrollment start rate limits and the salted IP hash", () => {
  it("groups IPv6 by /64 (and /48), IPv4 by address (and /24)", () => {
    expect(ipBuckets("203.0.113.7")).toEqual({ fine: "203.0.113.7", coarse: "203.0.113.0/24" });
    expect(ipBuckets("::ffff:203.0.113.7").fine).toBe("203.0.113.7");
    const a = ipBuckets("2001:db8:1:2:aaaa:bbbb:cccc:dddd");
    const b = ipBuckets("2001:0db8:0001:0002::1");
    expect(a.fine).toBe(b.fine);
    expect(a.fine).toBe("2001:db8:1:2::/64");
    expect(ipBuckets("2001:db8:1:3::1").fine).not.toBe(a.fine);
    expect(ipBuckets("2001:db8:1:3::1").coarse).toBe(a.coarse);
    expect(a.coarse).toBe("2001:db8:1::/48");
    expect(ipBuckets("::1").fine).toBe("0:0:0:0::/64");
    expect(ipBuckets("garbage")).toEqual({ fine: "unknown", coarse: "unknown" });
  });

  const start = (ip: string, e = env as unknown as Cloudflare.Env) =>
    call("/api/enroll/start", { method: "POST", headers: { "cf-connecting-ip": ip }, json: { name: "x", pubkey: PUBKEY } }, e);

  it("one IPv6 /64 gets 10 pending enrollments however the low bits vary; another /64 still works", async () => {
    await env.DB.prepare("DELETE FROM enrollments").run();
    for (let i = 0; i < 10; i++) expect((await start(`2001:db8:aa:bb:${i}::${i + 1}`)).status).toBe(200);
    const r = await start("2001:db8:aa:bb:ffff::1");
    expect(r.status).toBe(429);
    expect((await jsonOf(r)).error).toBe("too_many_pending_enrollments");
    expect((await start("2001:db8:aa:cc::1")).status).toBe(200); // another /64 of the same /48
    await env.DB.prepare("DELETE FROM enrollments").run();
  });

  it("a /48 (or IPv4 /24) cannot hold more than the per-network cap, and honest users elsewhere are unaffected", async () => {
    await env.DB.prepare("DELETE FROM enrollments").run();
    let ok = 0;
    for (let i = 0; i < 40; i++) if ((await start(`2001:db8:dd:${i.toString(16)}::1`)).status === 200) ok++;
    expect(ok).toBe(30);
    expect((await start("198.51.100.20")).status).toBe(200);
    await env.DB.prepare("DELETE FROM enrollments").run();
  });

  it("stores a salted hash: not sha256 of the bare address, and stable per salt", async () => {
    await env.DB.prepare("DELETE FROM enrollments").run();
    resetIpSalt();
    expect((await start("192.0.2.55")).status).toBe(200);
    const row = await env.DB.prepare("SELECT ip_hash, ip_group, expires_at - created_at AS ttl FROM enrollments").first<{ ip_hash: string; ip_group: string; ttl: number }>();
    expect(row!.ip_hash).not.toBe(await sha256hex("ip:192.0.2.55"));
    expect(row!.ip_group).toMatch(/^[0-9a-f]{64}$/);
    expect(row!.ttl).toBe(600_000);
    const salt = await env.DB.prepare("SELECT value FROM server_secrets WHERE name = 'ip_hash_salt'").first<{ value: string }>();
    expect(salt!.value).toMatch(/^[0-9a-f]{64}$/);
    expect(row!.ip_hash).toBe(await sha256hex(`ip:${salt!.value}:192.0.2.55`));
    // the salt is generated once and stays
    resetIpSalt();
    expect((await start("192.0.2.56")).status).toBe(200);
    expect((await env.DB.prepare("SELECT COUNT(*) AS n FROM server_secrets").first<{ n: number }>())!.n).toBe(1);
    await env.DB.prepare("DELETE FROM enrollments").run();
  });

  it("uses the IP_HASH_SALT secret when present", async () => {
    await env.DB.prepare("DELETE FROM enrollments").run();
    const e = new Proxy(env as unknown as Cloudflare.Env, { get: (t, k) => (k === "IP_HASH_SALT" ? "owner-chosen-salt" : Reflect.get(t, k)) });
    expect((await start("192.0.2.77", e)).status).toBe(200);
    const row = await env.DB.prepare("SELECT ip_hash FROM enrollments").first<{ ip_hash: string }>();
    expect(row!.ip_hash).toBe(await sha256hex("ip:owner-chosen-salt:192.0.2.77"));
    await env.DB.prepare("DELETE FROM enrollments").run();
  });
});

describe("WS-12: wrong approval codes", () => {
  it("are audited per identity and rate limited", async () => {
    const who = freshEmail("guesser");
    await ensureAccount(who);
    const approve = (code: string) => call("/app/api/enrollments/approve", { method: "POST", as: who, json: { user_code: code } });
    for (let i = 0; i < 10; i++) expect((await approve("ABCD-EFGH")).status).toBe(404);
    const blocked = await approve("ABCD-EFGH");
    expect(blocked.status).toBe(429);
    expect((await jsonOf(blocked)).error).toBe("too_many_wrong_codes");
    const n = await bind("SELECT COUNT(*) AS n FROM audit_log WHERE actor_email = ?1 AND action = 'enrollment.bad_code'", who).first<{ n: number }>();
    expect(n!.n).toBe(10);
    // a different identity is not affected, and the right code still works for it
    const s = await jsonOf(await call("/api/enroll/start", { method: "POST", json: { name: "ok", pubkey: PUBKEY } }));
    await ensureAccount(USER);
    expect((await call("/app/api/enrollments/approve", { method: "POST", as: USER, json: { user_code: s.user_code } })).status).toBe(200);
    void ADMIN;
  });
});

describe("WS-14: variant reports", () => {
  it("ignore profile ids that are not in the caller's account", async () => {
    const a = await enrollDevice("a", freshEmail("va"));
    const b = await enrollDevice("b", freshEmail("vb"));
    const mine = await newProfile(a, "mine");
    const foreign = await newProfile(b, "theirs");
    const v = (pid: string) => ({ profile_id: pid, family: "firefox", local_name: "default" });
    const r = await call("/api/devices/me/variants", { method: "PUT", token: a.access, json: [v(mine), v(foreign), v("01ARZ3NDEKTSV4RRFFQ69G5FAV")] });
    expect(r.status).toBe(200);
    expect((await jsonOf(r)).count).toBe(1);
    const rows = await bind("SELECT profile_id FROM device_variants WHERE device_id = ?1", a.deviceId).all<{ profile_id: string }>();
    expect(rows.results.map((x) => x.profile_id)).toEqual([mine]);
  });
});
