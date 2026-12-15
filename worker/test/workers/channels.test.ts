import { env } from "cloudflare:workers";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { setReleasePubkeyForTests } from "../../src/agent";
import { channelFromHeader, resetTargetCache } from "../../src/target";
import { ADMIN, call, enrollDevice, ensureAccount, freshEmail, jsonOf } from "./helpers";

// Release channels (DESIGN section 49.7): main = newest plain release, beta = newest of any kind, the lock beats both.

let pair: CryptoKeyPair;
const b64 = (u: Uint8Array) => btoa(String.fromCharCode(...u));
const sign = async (text: string) => b64(new Uint8Array(await crypto.subtle.sign({ name: "Ed25519" }, pair.privateKey, new TextEncoder().encode(text)))) + "\n";

beforeEach(async () => {
  resetTargetCache();
  const old = (await env.BLOBS.list({ prefix: "agent/" })).objects.map((o) => o.key);
  if (old.length) await env.BLOBS.delete(old);
  await env.DB.prepare("DELETE FROM update_target").run();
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
const lock = (version: string, rollback = false) => call("/app/api/admin/update-target", { method: "PUT", as: ADMIN, json: { version, rollback } });

describe("channel resolution", () => {
  it("parses the header: only beta is beta", () => {
    expect(channelFromHeader("beta")).toBe("beta");
    expect(channelFromHeader(" Beta ")).toBe("beta");
    expect(channelFromHeader("main")).toBe("main");
    expect(channelFromHeader("nightly")).toBe("main");
    expect(channelFromHeader("")).toBe("main");
    expect(channelFromHeader(null)).toBe("main");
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
    expect(await cfg()).toMatchObject({ mode: "remote", main: "0.10.9", beta: "0.11.0-b.2", locked: null });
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

  it("device responses carry the target of the channel the device sends", async () => {
    await publish("0.10.9", true);
    await publish("0.11.0-b.1");
    const dev = await enrollDevice("DESKTOP", freshEmail("chd"));
    expect((await call("/api/me", { token: dev.access })).headers.get("x-foxsync-target")).toBe("0.10.9");
    expect((await call("/api/me", { token: dev.access, headers: ch("beta") })).headers.get("x-foxsync-target")).toBe("0.11.0-b.1");
    expect((await call("/api/me", { token: dev.access, headers: ch("junk") })).headers.get("x-foxsync-target")).toBe("0.10.9");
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

describe("the account's default channel", () => {
  it("is set through the settings API (browser and device), validated, audited and shown to the daemons", async () => {
    const email = freshEmail("acch");
    const d = await enrollDevice("pc", email);
    const put = (json: unknown) => call("/app/api/settings", { method: "PUT", as: email, json: json as any });
    expect((await jsonOf(await call("/app/api/settings", { as: email }))).update_channel).toBeNull();
    expect((await jsonOf(await call("/app/api/settings", { as: email }))).defaults.update_channel).toBe("main");
    expect((await put({ update_channel: "nightly" })).status).toBe(400);
    expect((await put({ update_channel: 1 })).status).toBe(400);
    expect((await put({ update_channel: "BETA" })).status).toBe(400);
    const ok = await put({ update_channel: "beta" });
    expect(ok.status).toBe(200);
    expect((await jsonOf(ok)).update_channel).toBe("beta");
    // other settings do not touch it
    expect((await put({ push_every_min: 5 })).status).toBe(200);
    expect((await jsonOf(await call("/api/sync-config", { token: d.access }))).settings.update_channel).toBe("beta");
    expect((await jsonOf(await call("/app/api/overview", { as: email }))).account.sync_settings.update_channel).toBe("beta");
    // a device may change it too (the CLI and the local GUI do)
    expect((await call("/api/settings", { method: "PUT", token: d.access, json: { update_channel: "main" } })).status).toBe(200);
    expect((await jsonOf(await call("/api/settings", { token: d.access }))).update_channel).toBe("main");
    expect((await call("/api/settings", { method: "PUT", token: d.access, json: { update_channel: "x" } })).status).toBe(400);
    // null = back to the default
    expect((await jsonOf(await put({ update_channel: null }))).update_channel).toBeNull();
    const { results } = await env.DB.prepare("SELECT detail FROM audit_log WHERE action = 'account.update_channel' AND target = ?1").bind(await ensureAccount(email)).all<{ detail: string }>();
    const got = results.map((r) => r.detail).map((d) => JSON.stringify(JSON.parse(d))).sort();
    expect(got).toEqual(
      [
        { from: null, to: "beta" },
        { from: "beta", to: "main" },
        { from: "main", to: null },
      ]
        .map((x) => JSON.stringify(x))
        .sort(),
    );
  });

  it("needs authentication and Access", async () => {
    expect((await call("/api/settings", { method: "PUT", json: { update_channel: "beta" } })).status).toBe(401);
    expect((await call("/app/api/settings", { method: "PUT", json: { update_channel: "beta" } })).status).toBeGreaterThanOrEqual(401);
  });

  it("one account's channel does not leak into another's", async () => {
    const a = freshEmail("la");
    const b = freshEmail("lb");
    await enrollDevice("pc", a);
    const db = await enrollDevice("pc", b);
    await call("/app/api/settings", { method: "PUT", as: a, json: { update_channel: "beta" } });
    expect((await jsonOf(await call("/api/sync-config", { token: db.access }))).settings.update_channel).toBeNull();
  });
});
