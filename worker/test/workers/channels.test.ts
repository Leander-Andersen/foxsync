import { env } from "cloudflare:workers";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { setReleasePubkeyForTests } from "../../src/agent";
import { channelFromHeader, resetTargetCache } from "../../src/target";
import { ADMIN, call, enrollDevice, ensureAccount, freshEmail, jsonOf } from "./helpers";

// Release channels (DESIGN section 49.7): main = newest plain release, beta = newest of any kind. One server-wide channel
// (administrator), a per-account override (administrator, for testing), and the lock beats both.

let pair: CryptoKeyPair;
const b64 = (u: Uint8Array) => btoa(String.fromCharCode(...u));
const sign = async (text: string) => b64(new Uint8Array(await crypto.subtle.sign({ name: "Ed25519" }, pair.privateKey, new TextEncoder().encode(text)))) + "\n";

beforeEach(async () => {
  resetTargetCache();
  const old = (await env.BLOBS.list({ prefix: "agent/" })).objects.map((o) => o.key);
  if (old.length) await env.BLOBS.delete(old);
  await env.DB.prepare("DELETE FROM update_target").run();
  await env.DB.prepare("DELETE FROM server_settings").run();
  await env.DB.prepare("DELETE FROM audit_log WHERE action = 'update_channel.set'").run();
  pair = (await crypto.subtle.generateKey({ name: "Ed25519" }, true, ["sign", "verify"])) as CryptoKeyPair;
  const spki = new Uint8Array((await crypto.subtle.exportKey("spki", pair.publicKey)) as ArrayBuffer);
  setReleasePubkeyForTests(`-----BEGIN PUBLIC KEY-----\n${b64(spki)}\n-----END PUBLIC KEY-----`);
});
afterEach(() => setReleasePubkeyForTests(null));

async function publish(v: string, legacy = false) {
  const manifest = JSON.stringify({ version: v, files: {} });
  const sig = await sign(manifest);
  await env.BLOBS.put(`agent/${v}/manifest.json`, manifest);
  await env.BLOBS.put(`agent/${v}/manifest.json.sig`, sig);
  if (legacy) {
    await env.BLOBS.put("agent/manifest.json", manifest);
    await env.BLOBS.put("agent/manifest.json.sig", sig);
  }
}
const ch = (c?: string): Record<string, string> => (c === undefined ? {} : { "x-foxsync-channel": c });
const served = async (channel?: string, path = "/agent/manifest.json") => {
  const r = await call(path, { headers: ch(channel) });
  return { target: r.headers.get("x-foxsync-target"), version: r.status === 200 && path.endsWith(".json") ? (JSON.parse(await r.text()) as { version: string }).version : null };
};
const setServer = (channel: unknown, as: string = ADMIN) => call("/app/api/admin/update-channel", { method: "PUT", as, json: { channel } });
const setOverride = (accountId: string, channel: unknown, as: string = ADMIN) =>
  call(`/app/api/admin/accounts/${accountId}/update-channel`, { method: "PUT", as, json: { channel } });
const lock = (version: string, rollback = false) => call("/app/api/admin/update-target", { method: "PUT", as: ADMIN, json: { version, rollback } });

describe("channel resolution", () => {
  it("parses the header: main and beta, anything else means none (the server's channel)", () => {
    expect(channelFromHeader("beta")).toBe("beta");
    expect(channelFromHeader(" Beta ")).toBe("beta");
    expect(channelFromHeader("main")).toBe("main");
    expect(channelFromHeader("nightly")).toBeNull();
    expect(channelFromHeader("")).toBeNull();
    expect(channelFromHeader(null)).toBeNull();
  });

  it("main follows the newest plain release, beta the newest of any kind, no header and unknown values are main", async () => {
    await publish("0.10.9", true);
    await publish("0.11.0-b.1");
    await publish("0.11.0-b.2");
    expect(await served()).toEqual({ target: "0.10.9", version: "0.10.9" });
    expect(await served("main")).toEqual({ target: "0.10.9", version: "0.10.9" });
    expect(await served("nightly")).toEqual({ target: "0.10.9", version: "0.10.9" });
    expect(await served("beta")).toEqual({ target: "0.11.0-b.2", version: "0.11.0-b.2" });
    expect((await served("beta", "/agent/manifest.json.sig")).target).toBe("0.11.0-b.2");
  });

  it("the web app's sidebar says what the computers get: main and beta, or the lock", async () => {
    await publish("0.10.9", true);
    await publish("0.11.0-b.2");
    const cfg = async () => {
      resetTargetCache();
      return jsonOf(await call("/app/ui-config.json"));
    };
    expect(await cfg()).toMatchObject({ mode: "remote", main: "0.10.9", beta: "0.11.0-b.2", locked: null, server_channel: "main" });
    await setServer("beta");
    expect(await cfg()).toMatchObject({ server_channel: "beta" });
    expect((await lock("0.11.0-b.2")).status).toBe(200);
    expect(await cfg()).toMatchObject({ locked: "0.11.0-b.2" });
  });

  it("beta never falls below main: a plain release sorts above its test builds", async () => {
    await publish("0.10.9", true);
    await publish("0.11.0-b.2");
    await publish("0.11.0");
    expect((await served("beta")).version).toBe("0.11.0");
    expect((await served("main")).version).toBe("0.11.0");
    await publish("0.11.1-b.1");
    resetTargetCache();
    expect((await served("beta")).version).toBe("0.11.1-b.1");
    expect((await served("main")).version).toBe("0.11.0");
  });

  it("an unverified test build is not a beta target", async () => {
    await publish("0.10.9", true);
    await publish("0.11.0-b.1");
    await env.BLOBS.put("agent/0.11.0-b.1/manifest.json", '{"version":"0.11.0-b.1","files":{"x":1}}');
    expect((await served("beta")).version).toBe("0.10.9");
  });

  it("no header and unknown values follow the server channel (main by default, beta when the server says so)", async () => {
    await publish("0.10.9", true);
    await publish("0.11.0-b.1");
    expect((await served()).version).toBe("0.10.9");
    expect((await setServer("beta")).status).toBe(200);
    expect(await served()).toEqual({ target: "0.11.0-b.1", version: "0.11.0-b.1" });
    expect((await served("nightly")).version).toBe("0.11.0-b.1");
    // a header that names a channel still picks it (agents echo what the device answers announced)
    expect((await served("main")).version).toBe("0.10.9");
    expect((await served("beta")).version).toBe("0.11.0-b.1");
    // the Linux-only manifest path of 0.10.x agents follows the server channel too (Go's default user-agent, no header)
    const r = await call("/agent/manifest.json", { headers: { "user-agent": "Go-http-client/1.1" } });
    expect(r.headers.get("x-foxsync-target")).toBeTruthy();
  });

  it("device responses announce the channel and a target that matches /agent/manifest.json fetched with that header", async () => {
    await publish("0.10.9", true);
    await publish("0.11.0-b.1");
    const email = freshEmail("chd");
    const dev = await enrollDevice("DESKTOP", email);
    const acc = await ensureAccount(email);
    const UA = { "user-agent": "foxsync-agent/0.11.0-b.4 (linux; amd64)" };
    const me = async () => {
      const r = await call("/api/me", { token: dev.access, headers: UA });
      return { target: r.headers.get("x-foxsync-target"), channel: r.headers.get("x-foxsync-channel") };
    };
    const consistent = async () => {
      const m = await me();
      const f = await served(m.channel ?? undefined);
      expect(f.target).toBe(m.target);
      expect(f.version).toBe(m.target);
      return m;
    };
    expect(await consistent()).toEqual({ target: "0.10.9", channel: "main" });
    // the request's own header does not matter on device routes: the answer is authoritative
    const r = await call("/api/me", { token: dev.access, headers: { ...UA, ...ch("beta") } });
    expect(r.headers.get("x-foxsync-channel")).toBe("main");
    expect((await setServer("beta")).status).toBe(200);
    expect(await consistent()).toEqual({ target: "0.11.0-b.1", channel: "beta" });
    // the account override beats the server channel; null follows it again
    expect((await setOverride(acc, "main")).status).toBe(200);
    expect(await consistent()).toEqual({ target: "0.10.9", channel: "main" });
    expect((await setOverride(acc, null)).status).toBe(200);
    expect(await consistent()).toEqual({ target: "0.11.0-b.1", channel: "beta" });
    // the lock beats both; the channel is still announced
    await lock("0.10.9", true);
    expect(await setOverride(acc, "beta")).toBeTruthy();
    expect(await consistent()).toEqual({ target: "0.10.9", channel: "beta" });
  });

  it("a 0.11.0-b.3 agent's own channel header is advisory only: no mismatch between its manifest and its device answers", async () => {
    await publish("0.10.9", true);
    await publish("0.11.0-b.1");
    const dev = await enrollDevice("DESKTOP", freshEmail("chb3"));
    const UA = { "user-agent": "foxsync-agent/0.11.0-b.3 (linux; amd64)" };
    // the server says main; this agent's local settings said beta
    const api = await call("/api/me", { token: dev.access, headers: { ...UA, ...ch("beta") } });
    const man = await call("/agent/manifest.json", { headers: { ...UA, ...ch("beta") } });
    expect(api.headers.get("x-foxsync-target")).toBe("0.10.9");
    expect(man.headers.get("x-foxsync-target")).toBe("0.10.9");
    expect((JSON.parse(await man.text()) as { version: string }).version).toBe("0.10.9");
    // and the other way round
    await setServer("beta");
    const api2 = await call("/api/me", { token: dev.access, headers: { ...UA, ...ch("main") } });
    const man2 = await call("/agent/manifest.json", { headers: { ...UA, ...ch("main") } });
    expect(api2.headers.get("x-foxsync-target")).toBe("0.11.0-b.1");
    expect(man2.headers.get("x-foxsync-target")).toBe("0.11.0-b.1");
    // a newer agent's header is honored on the manifest
    const man3 = await call("/agent/manifest.json", { headers: { "user-agent": "foxsync-agent/0.11.0-b.4 (linux; amd64)", ...ch("main") } });
    expect(man3.headers.get("x-foxsync-target")).toBe("0.10.9");
    // only the three test builds are special: any other version (0.10.x sends no header, a 0.2.0 test agent does) is honored
    const man4 = await call("/agent/manifest.json", { headers: { "user-agent": "foxsync-agent/0.2.0 (linux; amd64)", ...ch("main") } });
    expect(man4.headers.get("x-foxsync-target")).toBe("0.10.9");
  });

  it("the lock beats the channel, for main and beta; clearing it returns everyone to the channel", async () => {
    await publish("0.10.9", true);
    await publish("0.11.0-b.1");
    await publish("0.11.0-b.2");
    expect((await lock("0.11.0-b.1")).status).toBe(200);
    expect(await served("main")).toEqual({ target: "0.11.0-b.1", version: "0.11.0-b.1" });
    expect(await served("beta")).toEqual({ target: "0.11.0-b.1", version: "0.11.0-b.1" });
    expect(await served()).toEqual({ target: "0.11.0-b.1", version: "0.11.0-b.1" });
    expect((await call("/agent/manifest.json", { headers: ch("beta") })).headers.get("x-foxsync-locked")).toBe("1");
    const o = await jsonOf(await call("/app/api/admin/update-target", { as: ADMIN }));
    expect(o.channels).toEqual({ main: "0.10.9", beta: "0.11.0-b.2" });
    expect(o.stored).toMatchObject({ version: "0.11.0-b.1" });
    expect(o.target).toMatchObject({ version: "0.11.0-b.1", source: "set" });
    expect((await call("/app/api/admin/update-target", { method: "DELETE", as: ADMIN })).status).toBe(200);
    expect((await served("main")).version).toBe("0.10.9");
    expect((await served("beta")).version).toBe("0.11.0-b.2");
    expect((await call("/agent/manifest.json", { headers: ch("beta") })).headers.get("x-foxsync-locked")).toBeNull();
    const o2 = await jsonOf(await call("/app/api/admin/update-target", { as: ADMIN }));
    expect(o2.stored).toBeNull();
    expect(o2.target.source).toBe("default");
  });

  it("a lock marked as roll back keeps the flag on both channels", async () => {
    await publish("0.10.9", true);
    await publish("0.11.0");
    await lock("0.10.9", true);
    const r = await call("/agent/manifest.json", { headers: ch("beta") });
    expect(r.headers.get("x-foxsync-rollback")).toBe("1");
    expect(r.headers.get("x-foxsync-target")).toBe("0.10.9");
  });

  it("a stale lock falls back to the channel", async () => {
    await publish("0.10.9", true);
    await publish("0.11.0-b.1");
    await lock("0.11.0-b.1");
    await env.BLOBS.delete(["agent/0.11.0-b.1/manifest.json", "agent/0.11.0-b.1/manifest.json.sig"]);
    resetTargetCache();
    expect((await served("beta")).version).toBe("0.10.9");
  });
});

describe("the server channel", () => {
  it("is set by an administrator, validated and audited; default main; shown in the update overview", async () => {
    await publish("0.10.9", true);
    await publish("0.11.0-b.1");
    const ov = async () => jsonOf(await call("/app/api/admin/update-target", { as: ADMIN }));
    expect((await ov()).server_channel).toBe("main");
    expect((await setServer("nightly")).status).toBe(400);
    expect((await setServer(null)).status).toBe(400);
    expect((await setServer("beta")).status).toBe(200);
    expect((await ov()).server_channel).toBe("beta");
    expect((await ov()).target.version).toBe("0.11.0-b.1");
    expect((await setServer("main")).status).toBe(200);
    expect((await ov()).server_channel).toBe("main");
    const { results } = await env.DB.prepare("SELECT detail, actor_email FROM audit_log WHERE action = 'update_channel.set' ORDER BY at, id").all<{ detail: string; actor_email: string }>();
    expect(results.map((r) => JSON.parse(r.detail))).toEqual([
      { from: "main", to: "beta" },
      { from: "beta", to: "main" },
    ]);
    expect(results[0]!.actor_email).toBe(ADMIN);
  });

  it("administrators only: a normal user, no login, and a device of a normal account are refused", async () => {
    const u = freshEmail("nu");
    await ensureAccount(u);
    expect((await setServer("beta", u)).status).toBe(403);
    expect((await call("/app/api/admin/update-channel", { method: "PUT", json: { channel: "beta" } })).status).toBeGreaterThanOrEqual(401);
    const d = await enrollDevice("pc", u);
    expect((await call("/api/admin/update-channel", { method: "PUT", token: d.access, json: { channel: "beta" } })).status).toBe(403);
    expect((await call("/api/admin/update-channel", { method: "PUT", json: { channel: "beta" } })).status).toBe(401);
    expect((await jsonOf(await call("/app/api/admin/update-target", { as: ADMIN }))).server_channel).toBe("main");
  });

  it("an administrator's device (the CLI) can set it", async () => {
    const d = await enrollDevice("pc", ADMIN);
    const r = await call("/api/admin/update-channel", { method: "PUT", token: d.access, json: { channel: "beta" } });
    expect(r.status).toBe(200);
    expect((await jsonOf(await call("/api/admin/update-target", { token: d.access }))).server_channel).toBe("beta");
    const { results } = await env.DB.prepare("SELECT actor_email FROM audit_log WHERE action = 'update_channel.set'").all<{ actor_email: string }>();
    expect(results.at(-1)!.actor_email).toBe("device:" + ADMIN);
  });
});

describe("the per-account override", () => {
  it("is set by an administrator only, validated, audited, listed, and null follows the server", async () => {
    const email = freshEmail("acch");
    const acc = await ensureAccount(email);
    const detail = async () => jsonOf(await call(`/app/api/admin/accounts/${acc}`, { as: ADMIN }));
    expect((await detail()).update_channel).toBeNull();
    expect((await setOverride(acc, "nightly")).status).toBe(400);
    expect((await setOverride(acc, undefined)).status).toBe(400);
    expect((await setOverride("01ARZ3NDEKTSV4RRFFQ69G5FAV", "beta")).status).toBe(404);
    expect((await setOverride(acc, "beta")).status).toBe(200);
    expect((await detail()).update_channel).toBe("beta");
    const list = await jsonOf(await call("/app/api/admin/accounts", { as: ADMIN }));
    expect(list.accounts.find((a: { id: string }) => a.id === acc).update_channel).toBe("beta");
    expect((await setOverride(acc, null)).status).toBe(200);
    expect((await detail()).update_channel).toBeNull();
    const { results } = await env.DB.prepare("SELECT detail FROM audit_log WHERE action = 'account.update_channel' AND target = ?1 ORDER BY at, id").bind(acc).all<{ detail: string }>();
    expect(results.map((r) => JSON.parse(r.detail))).toEqual([
      { from: null, to: "beta" },
      { from: "beta", to: null },
    ]);
  });

  it("a normal user cannot set it: not on the admin route, not on the settings routes (browser and device)", async () => {
    const email = freshEmail("nu2");
    const acc = await ensureAccount(email);
    const d = await enrollDevice("pc", email);
    expect((await setOverride(acc, "beta", email)).status).toBe(403);
    // an older agent or GUI sends update_channel with the other settings: the rest still saves, the channel is ignored
    const put = await call("/app/api/settings", { method: "PUT", as: email, json: { push_every_min: 7, update_channel: "beta" } });
    expect(put.status).toBe(200);
    const body = await jsonOf(put);
    expect(body.push_every_min).toBe(7);
    expect(body.update_channel).toBeUndefined();
    const dput = await call("/api/settings", { method: "PUT", token: d.access, json: { poll_every_min: 5, update_channel: "beta" } });
    expect(dput.status).toBe(200);
    expect((await jsonOf(dput)).poll_every_min).toBe(5);
    expect((await call("/app/api/settings", { method: "PUT", as: email, json: { update_channel: "nonsense" } })).status).toBe(200);
    const row = await env.DB.prepare("SELECT update_channel FROM accounts WHERE id = ?1").bind(acc).first<{ update_channel: string | null }>();
    expect(row!.update_channel).toBeNull();
    expect((await jsonOf(await call("/api/sync-config", { token: d.access }))).settings.update_channel).toBeUndefined();
    expect((await jsonOf(await call("/app/api/overview", { as: email }))).account.sync_settings.update_channel).toBeUndefined();
    const n = await env.DB.prepare("SELECT COUNT(*) AS n FROM audit_log WHERE action = 'account.update_channel' AND target = ?1").bind(acc).first<{ n: number }>();
    expect(n!.n).toBe(0);
  });

  it("precedence: lock > account override > server channel, and one account's override does not leak into another", async () => {
    await publish("0.10.9", true);
    await publish("0.11.0-b.1");
    await publish("0.11.0-b.2");
    const a = freshEmail("pa");
    const b = freshEmail("pb");
    const da = await enrollDevice("pc", a);
    const db = await enrollDevice("pc", b);
    const target = async (d: { access: string }) => (await call("/api/me", { token: d.access, headers: { "user-agent": "foxsync-agent/0.11.0-b.4 (linux; amd64)" } })).headers.get("x-foxsync-target");
    expect(await target(da)).toBe("0.10.9");
    await setOverride(await ensureAccount(a), "beta");
    expect(await target(da)).toBe("0.11.0-b.2");
    expect(await target(db)).toBe("0.10.9");
    await setServer("beta");
    await setOverride(await ensureAccount(b), "main");
    expect(await target(da)).toBe("0.11.0-b.2");
    expect(await target(db)).toBe("0.10.9");
    await lock("0.11.0-b.1");
    expect(await target(da)).toBe("0.11.0-b.1");
    expect(await target(db)).toBe("0.11.0-b.1");
  });
});

describe("caching", () => {
  it("the latest manifest says it varies by channel and user agent; a per-version file does not", async () => {
    await publish("0.10.9", true);
    expect((await call("/agent/manifest.json")).headers.get("vary")).toBe("x-foxsync-channel, user-agent");
    expect((await call("/agent/manifest.json.sig")).headers.get("vary")).toBe("x-foxsync-channel, user-agent");
    expect((await call("/agent/0.10.9/manifest.json")).headers.get("vary")).toBeNull();
  });
});
