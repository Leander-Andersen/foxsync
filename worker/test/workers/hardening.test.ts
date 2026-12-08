import { env } from "cloudflare:workers";
import { describe, expect, it } from "vitest";
import { gcBlobs } from "../../src/gc";
import { ulid } from "../../src/util";
import { ADMIN, WRAPPED, baseEnv, call, enrollDevice, ensureAccount, freshEmail, jsonOf, newProfile, putBlob, withVars, type Dev } from "./helpers";

const e = () => baseEnv();
const DAY = 86_400_000;
const r2key = (id: string) => `blobs/${id.slice(0, 2)}/${id}`;

async function ageBlob(id: string, now: number) {
  await env.DB.prepare("UPDATE blobs SET created_at = ?1, last_seen_at = ?1 WHERE id = ?2").bind(now - 3 * DAY, id).run();
}

describe("WS-11: GC versus blob reuse", () => {
  it("a blob the GC just removed from D1 is reported missing, not present (check and commit cannot reference it)", async () => {
    const d = await enrollDevice();
    const id = await putBlob(d);
    const now = Date.now();
    await ageBlob(id, now);
    let seen: string[] | null = null;
    await gcBlobs(
      e(),
      now,
      {
        afterD1Delete: async () => {
          // the interleaving: a device asks while the GC is between its D1 delete and its R2 delete
          seen = (await jsonOf(await call("/api/blobs/check", { method: "POST", token: d.access, json: { ids: [id] } }))).missing;
        },
      },
    );
    expect(seen).toEqual([id]); // before the fix the ownership row was still there and this was []
    expect(await env.BLOBS.head(r2key(id))).toBeNull();
  });

  it("an upload while the GC is between its steps is told to retry; afterwards it works and the object is whole", async () => {
    const d = await enrollDevice();
    const bytes = crypto.getRandomValues(new Uint8Array(64));
    const id = await putBlob(d, bytes);
    const now = Date.now();
    await ageBlob(id, now);
    const put = () => call(`/api/blobs/${id}`, { method: "PUT", token: d.access, body: bytes });
    const seen: number[] = [];
    await gcBlobs(e(), now, {
      // the exact interleaving of the old code: rows gone, object still there
      afterD1Delete: async () => void seen.push((await put()).status),
      // and after the object is gone but before the row is removed
      afterR2Delete: async () => void seen.push((await put()).status),
    });
    expect(seen).toEqual([503, 503]);
    expect(await env.DB.prepare("SELECT 1 AS x FROM blob_owners WHERE blob_id = ?1").bind(id).first()).toBeNull();
    expect(await env.DB.prepare("SELECT 1 AS x FROM blobs WHERE id = ?1").bind(id).first()).toBeNull();
    expect(await env.BLOBS.head(r2key(id))).toBeNull();
    // the device retries: the blob is registered again with its object
    expect((await put()).status).toBe(201);
    expect(await env.BLOBS.head(r2key(id))).not.toBeNull();
    expect(await env.DB.prepare("SELECT 1 AS x FROM blob_owners WHERE blob_id = ?1").bind(id).first()).not.toBeNull();
    expect((await jsonOf(await call("/api/blobs/check", { method: "POST", token: d.access, json: { ids: [id] } }))).missing).toEqual([]);
  });

  it("a GC that died after marking is finished by the next run", async () => {
    const d = await enrollDevice();
    const id = await putBlob(d);
    await env.DB.prepare("UPDATE blobs SET deleting = 1 WHERE id = ?1").bind(id).run();
    await env.DB.prepare("DELETE FROM blob_owners WHERE blob_id = ?1").bind(id).run();
    expect(await gcBlobs(e(), Date.now())).toBe(1);
    expect(await env.BLOBS.head(r2key(id))).toBeNull();
    expect(await env.DB.prepare("SELECT 1 AS x FROM blobs WHERE id = ?1").bind(id).first()).toBeNull();
  });

  it("an object with no rows (a GC that died) is garbage: a fresh upload of that id replaces it", async () => {
    const d = await enrollDevice();
    const id = await putBlob(d, crypto.getRandomValues(new Uint8Array(64)));
    await env.DB.prepare("DELETE FROM blobs WHERE id = ?1").bind(id).run();
    await env.DB.prepare("DELETE FROM blob_owners WHERE blob_id = ?1").bind(id).run();
    const fresh = crypto.getRandomValues(new Uint8Array(64)); // same id, other ciphertext
    expect((await call(`/api/blobs/${id}`, { method: "PUT", token: d.access, body: fresh })).status).toBe(201);
    const got = new Uint8Array(await (await env.BLOBS.get(r2key(id)))!.arrayBuffer());
    expect(got).toEqual(fresh);
    expect(await env.DB.prepare("SELECT 1 AS x FROM blob_owners WHERE blob_id = ?1").bind(id).first()).not.toBeNull();
  });
});

describe("WS-13: pre-0.5.1 key verifiers", () => {
  const GOOD = "ab".repeat(32);
  const EVIL = "cd".repeat(32);
  async function sha(v: string): Promise<string> {
    const raw = new Uint8Array(32).map((_, i) => parseInt(v.slice(2 * i, 2 * i + 2), 16));
    return [...new Uint8Array(await crypto.subtle.digest("SHA-256", raw))].map((b) => b.toString(16).padStart(2, "0")).join("");
  }
  async function setup() {
    const email = freshEmail("v13");
    await ensureAccount(email);
    const a = await enrollDevice("a", email);
    const b = await enrollDevice("b", email);
    const keyId = ulid();
    // a key made before 0.5.1: no verifier; both devices hold their copy
    expect((await call("/api/keys", { method: "POST", token: a.access, json: { key_id: keyId, wrapped: WRAPPED } })).status).toBe(201);
    expect((await call(`/api/devices/${b.deviceId}/keys`, { method: "POST", token: a.access, json: { key_id: keyId, wrapped: WRAPPED } })).status).toBe(200);
    const vote = (d: Dev, v: string) => call(`/api/keys/${keyId}/verifier`, { method: "POST", token: d.access, json: { verifier_hash: v } });
    const stored = async () =>
      (await env.DB.prepare("SELECT verifier_hash AS h FROM account_keys WHERE key_id = ?1").bind(keyId).first<{ h: string | null }>())!.h;
    return { email, a, b, keyId, vote, stored };
  }

  it("a device with a stolen token cannot pin a wrong verifier by being first", async () => {
    const { a, b, vote, stored } = await setup();
    expect((await jsonOf(await vote(b, await sha(EVIL)))).pending).toBe(true); // the attacker goes first
    expect(await stored()).toBeNull();
    expect((await jsonOf(await vote(a, await sha(GOOD)))).pending).toBe(true); // differing votes: nothing decided
    expect(await stored()).toBeNull();
  });

  it("two devices that agree set it, even after a wrong vote was cast first", async () => {
    const { email, a, b, keyId, vote, stored } = await setup();
    const c = await enrollDevice("c", email);
    await call(`/api/devices/${c.deviceId}/keys`, { method: "POST", token: a.access, json: { key_id: keyId, wrapped: WRAPPED } });
    await vote(b, await sha(EVIL));
    await vote(a, await sha(GOOD));
    expect(await stored()).toBeNull();
    await vote(c, await sha(GOOD));
    expect(await stored()).toBe(await sha(GOOD));
    expect(await env.DB.prepare("SELECT 1 AS x FROM key_verifier_votes WHERE key_id = ?1").bind(keyId).first()).toBeNull();
  });

  it("the owner accepts one proposal in the browser; a stranger and a device cannot", async () => {
    const { email, a, keyId, vote, stored } = await setup();
    await vote(a, await sha(GOOD));
    const pend = await jsonOf(await call("/app/api/keys/pending-verifiers", { as: email }));
    const gh = (await sha(GOOD)).slice(0, 8);
    expect(pend.pending).toEqual([expect.objectContaining({ key_id: keyId, hash_prefix: gh, votes: 1, disagree: false, devices: [expect.objectContaining({ device_id: a.deviceId })] })]);
    expect(JSON.stringify(pend)).not.toContain(await sha(GOOD)); // only the prefix is shown
    const url = `/app/api/keys/${keyId}/verifier/accept`;
    const stranger = freshEmail("v13x");
    await ensureAccount(stranger);
    expect((await call(url, { method: "POST", as: stranger, json: { device_id: a.deviceId } })).status).toBe(404);
    expect((await call(url, { method: "POST", token: a.access, json: { device_id: a.deviceId } })).status).toBeGreaterThanOrEqual(400);
    expect(await stored()).toBeNull();
    expect((await call(url, { method: "POST", as: email, json: { device_id: a.deviceId, hash_prefix: "00000000" } })).status).toBe(404); // not what was shown
    expect((await call(url, { method: "POST", as: email, json: { device_id: a.deviceId, hash_prefix: gh } })).status).toBe(200);
    expect(await stored()).toBe(await sha(GOOD));
    const src = await env.DB.prepare("SELECT verifier_source AS s FROM account_keys WHERE key_id = ?1").bind(keyId).first<{ s: string }>();
    expect(src!.s).toBe("accept");
    const log = await env.DB.prepare("SELECT detail FROM audit_log WHERE action = 'key.verifier_accept' AND target = ?1").bind(keyId).first<{ detail: string }>();
    expect(JSON.parse(log!.detail)).toMatchObject({ device: a.deviceId, hash_prefix: gh });
  });

  it("disagreeing proposals are listed as separate groups, flagged, each with its own votes", async () => {
    const { email, a, b, keyId, vote } = await setup();
    await vote(a, await sha(GOOD));
    await vote(b, await sha(EVIL));
    const pend = (await jsonOf(await call("/app/api/keys/pending-verifiers", { as: email }))).pending;
    expect(pend.length).toBe(2);
    expect(pend.every((g: any) => g.key_id === keyId && g.disagree === true && g.votes === 1)).toBe(true);
    expect(new Set(pend.map((g: any) => g.hash_prefix)).size).toBe(2);
  });

  it("two devices agreeing is audited with both device ids and the hash prefix, and marks the source", async () => {
    const { a, b, keyId, vote, stored } = await setup();
    await vote(a, await sha(GOOD));
    await vote(b, await sha(GOOD));
    expect(await stored()).toBe(await sha(GOOD));
    const row = await env.DB.prepare("SELECT detail FROM audit_log WHERE action = 'key.verifier_promoted' AND target = ?1").bind(keyId).first<{ detail: string }>();
    const d = JSON.parse(row!.detail);
    expect(d.devices.sort()).toEqual([a.deviceId, b.deviceId].sort());
    expect(d.hash_prefix).toBe((await sha(GOOD)).slice(0, 8));
    const src = await env.DB.prepare("SELECT verifier_source AS s FROM account_keys WHERE key_id = ?1").bind(keyId).first<{ s: string }>();
    expect(src!.s).toBe("votes");
  });

  it("an admin can reset an affected key: verifier and proposals are cleared and the holders propose again", async () => {
    const { email, a, b, keyId, vote, stored } = await setup();
    // a verifier set wrongly by the old first-wins rule
    await env.DB.prepare("UPDATE account_keys SET verifier_hash = ?1 WHERE key_id = ?2").bind(await sha(EVIL), keyId).run();
    const acc = (await jsonOf(await call("/api/me", { token: a.access }))).account.id;
    const url = `/app/api/admin/accounts/${acc}/keys/${keyId}/verifier/reset`;
    expect((await call(url, { method: "POST", as: email })).status).toBe(403); // not an admin
    // set when the key was created (or by the old Worker): refused unless forced
    const refused = await call(url, { method: "POST", as: ADMIN, json: {} });
    expect(refused.status).toBe(409);
    expect((await jsonOf(refused)).error).toBe("verifier_from_creation");
    expect(await stored()).not.toBeNull();
    expect((await call(url, { method: "POST", as: ADMIN, json: { force: true } })).status).toBe(200);
    expect(await stored()).toBeNull();
    await vote(a, await sha(GOOD));
    await vote(b, await sha(GOOD));
    expect(await stored()).toBe(await sha(GOOD));
    // a verifier that came from votes resets without force
    expect((await call(url, { method: "POST", as: ADMIN, json: {} })).status).toBe(200);
    expect(await stored()).toBeNull();
    const log = await env.DB.prepare("SELECT COUNT(*) AS n FROM audit_log WHERE action = 'key.verifier_reset' AND target = ?1").bind(keyId).first<{ n: number }>();
    expect(log!.n).toBe(2);
  });
});

describe("WS-15: dev bypass needs a second variable", () => {
  it("DEV_BYPASS_ACCESS alone does not open /app/api, even on a loopback host", async () => {
    const worker = (await import("../../src/index")).default;
    const only = withVars({ DEV_BYPASS_ACCESS: "true", DEV_BYPASS_LOCAL_ONLY: "", ACCESS_TEAM_DOMAIN: "", ACCESS_AUD: "" });
    const r = await worker.fetch(new Request("http://localhost/app/api/session", { headers: { "x-dev-email": "x@example.org" } }), only);
    expect(r.status).toBe(503);
    const wrong = withVars({ DEV_BYPASS_ACCESS: "true", DEV_BYPASS_LOCAL_ONLY: "true", ACCESS_TEAM_DOMAIN: "", ACCESS_AUD: "" });
    expect((await worker.fetch(new Request("http://localhost/app/api/session"), wrong)).status).toBe(503);
    // a configured Access AUD (production always has one) refuses the bypass even when both variables are set
    const withAud = withVars({ ACCESS_TEAM_DOMAIN: "team.example.org", ACCESS_AUD: "aud123" });
    expect((await worker.fetch(new Request("http://localhost/app/api/session"), withAud)).status).toBe(401);
    // both set (the test setup): works on loopback, still refused on a real hostname
    const both = withVars({ ACCESS_TEAM_DOMAIN: "", ACCESS_AUD: "" });
    expect((await worker.fetch(new Request("http://localhost/app/api/session"), both)).status).toBe(200);
    expect((await worker.fetch(new Request("https://foxsync.example.org/app/api/session"), both)).status).toBe(503);
  });
});

describe("PF-5: head reads come from D1", () => {
  async function commitOn(d: Dev, pid: string, base: string | null) {
    const manifest = await putBlob(d);
    return call(`/api/profiles/${pid}/layers/firefox/commits`, {
      method: "POST",
      token: d.access,
      json: { base, manifest_blob: manifest, size: 1, blobs: [manifest] },
    });
  }
  const head = async (d: Dev, pid: string) => (await jsonOf(await call(`/api/profiles/${pid}/layers/firefox/head`, { token: d.access }))).head;

  it("a head read right after a commit sees it, and a profile without commits reads null", async () => {
    const d = await enrollDevice();
    const pid = await newProfile(d);
    expect(await head(d, pid)).toBeNull();
    const c1 = await jsonOf(await commitOn(d, pid, null));
    expect(await head(d, pid)).toBe(c1.id);
    const c2 = await jsonOf(await commitOn(d, pid, c1.id));
    expect(await head(d, pid)).toBe(c2.id);
    // the compare-and-swap still sits in the Durable Object: a stale base is refused with the real head
    const stale = await commitOn(d, pid, c1.id);
    expect(stale.status).toBe(409);
    expect((await jsonOf(stale)).head).toBe(c2.id);
  });

  it("a Durable Object left behind by a crash (D1 written, DO not) repairs itself from D1 on the next commit", async () => {
    const d = await enrollDevice();
    const pid = await newProfile(d);
    const c1 = await jsonOf(await commitOn(d, pid, null));
    // the interleaving: a second commit's D1 batch landed, the DO never moved its head
    const c2id = ulid();
    await env.DB.batch([
      env.DB.prepare(
        `INSERT INTO snapshots (id, profile_id, layer, parent_id, device_id, created_at, size, manifest_blob, ref_parent, ref_base)
         SELECT ?1, profile_id, layer, id, device_id, ?2, 1, manifest_blob, id, 0 FROM snapshots WHERE id = ?3`,
      ).bind(c2id, Date.now(), c1.id),
      env.DB.prepare("UPDATE layer_heads SET snapshot_id = ?1 WHERE profile_id = ?2 AND layer = 'firefox'").bind(c2id, pid),
    ]);
    expect(await head(d, pid)).toBe(c2id); // readers see it
    const next = await commitOn(d, pid, c2id); // a device that read it can commit on top
    expect(next.status).toBe(201);
    expect(await head(d, pid)).toBe((await jsonOf(next)).id);
  });

  it("a commit on the stale base is refused with 409 when D1 already moved on (no fork)", async () => {
    const d = await enrollDevice();
    const pid = await newProfile(d);
    const c1 = await jsonOf(await commitOn(d, pid, null));
    const c2id = ulid();
    await env.DB.batch([
      env.DB.prepare(
        `INSERT INTO snapshots (id, profile_id, layer, parent_id, device_id, created_at, size, manifest_blob, ref_parent, ref_base)
         SELECT ?1, profile_id, layer, id, device_id, ?2, 1, manifest_blob, id, 0 FROM snapshots WHERE id = ?3`,
      ).bind(c2id, Date.now(), c1.id),
      env.DB.prepare("UPDATE layer_heads SET snapshot_id = ?1 WHERE profile_id = ?2 AND layer = 'firefox'").bind(c2id, pid),
    ]);
    // the Durable Object still says c1: a commit on c1 must not be accepted
    const stale = await commitOn(d, pid, c1.id);
    expect(stale.status).toBe(409);
    expect((await jsonOf(stale)).head).toBe(c2id);
    expect(await head(d, pid)).toBe(c2id);
  });
});

describe("PF-12: the overview batches its D1 queries", () => {
  it("answers the same and makes few D1 round trips", async () => {
    const d = await enrollDevice();
    await newProfile(d, "Work");
    let trips = 0;
    const real = baseEnv().DB;
    const stmt = (s: D1PreparedStatement): D1PreparedStatement =>
      new Proxy(s, {
        get(t, k) {
          if (k === "bind") return (...a: unknown[]) => stmt(t.bind(...a));
          if (k === "all" || k === "first" || k === "run" || k === "raw") return (...a: unknown[]) => (trips++, (t as any)[k](...a));
          return Reflect.get(t, k);
        },
      });
    const db = new Proxy(real, {
      get(t, k) {
        if (k === "prepare") return (q: string) => stmt(t.prepare(q));
        if (k === "batch") return (l: D1PreparedStatement[]) => (trips++, t.batch(l.map((x) => (x as any)))); // statements are proxies of real ones
        return Reflect.get(t, k);
      },
    });
    const counted = new Proxy(baseEnv(), { get: (t, k) => (k === "DB" ? db : Reflect.get(t, k)) });
    const accountId = (await jsonOf(await call("/api/me", { token: d.access }))).account.id;
    const { overview } = await import("../../src/overview");
    trips = 0;
    const r = await overview(counted as typeof counted, accountId, false);
    expect(r.status).toBe(200);
    const body = await jsonOf(r);
    expect(body.profiles.map((p: { name: string }) => p.name)).toContain("Work");
    expect(trips).toBeLessThanOrEqual(6); // was 13: eight account queries in series plus five usage reads
  });
});
