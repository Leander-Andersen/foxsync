import { env } from "cloudflare:workers";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { setReleasePubkeyForTests } from "../../src/agent";
import { resetTargetCache } from "../../src/target";
import { ADMIN, call, enrollDevice, jsonOf, newProfile, putBlob } from "./helpers";

// The commit floor (DESIGN section 56): uploads from a too-old agent are refused with 426 agent_too_old, nothing else is.

let pair: CryptoKeyPair;
const b64 = (u: Uint8Array) => btoa(String.fromCharCode(...u));
const sign = async (text: string) => b64(new Uint8Array(await crypto.subtle.sign({ name: "Ed25519" }, pair.privateKey, new TextEncoder().encode(text)))) + "\n";

beforeEach(async () => {
  resetTargetCache();
  const old = (await env.BLOBS.list({ prefix: "agent/" })).objects.map((o) => o.key);
  if (old.length) await env.BLOBS.delete(old);
  await env.DB.prepare("DELETE FROM update_target").run();
  await env.DB.prepare("DELETE FROM server_settings").run();
  await env.DB.prepare("UPDATE accounts SET update_channel = NULL").run();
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
  resetTargetCache();
}
async function publishLinux(v: string) {
  const manifest = JSON.stringify({ version: v, files: {} });
  await env.BLOBS.put(`agent/${v}/manifest-linux.json`, manifest);
  await env.BLOBS.put(`agent/${v}/manifest-linux.json.sig`, await sign(manifest));
  resetTargetCache();
}
const setServer = (channel: string) => call("/app/api/admin/update-channel", { method: "PUT", as: ADMIN, json: { channel } });
const setMin = (version: string | null) => call("/app/api/admin/min-main-version", { method: "PUT", as: ADMIN, json: { version } });
const lock = (version: string) => call("/app/api/admin/update-target", { method: "PUT", as: ADMIN, json: { version, rollback: false } });

async function setup() {
  const dev = await enrollDevice();
  const pid = await newProfile(dev, "Work");
  return { dev, pid };
}
async function commit(s: { dev: { access: string }; pid: string }, ua: string | null) {
  const manifest = await putBlob(s.dev as never);
  return call(`/api/profiles/${s.pid}/layers/common/commits`, {
    method: "POST",
    token: s.dev.access,
    headers: ua === null ? {} : { "user-agent": ua },
    json: { base: null, manifest_blob: manifest, size: 1, blobs: [] },
  });
}
const agent = (v: string) => `foxsync-agent/${v} (linux; amd64)`;

describe("commit floor", () => {
  it("no published release: no floor, any agent commits", async () => {
    const s = await setup();
    expect((await commit(s, "foxsync-agent/0")).status).toBe(201);
    expect((await commit(s, null)).status).toBe(409); // head moved: it got past the floor
  });

  it("main: the default floor is one release behind the newest plain release", async () => {
    await publish("0.10.9", true);
    await publish("0.11.0");
    await publish("0.12.0-b.1");
    const s = await setup();
    const r = await commit(s, agent("0.10.8"));
    expect(r.status).toBe(426);
    expect(await jsonOf(r)).toEqual({ error: "agent_too_old", min_version: "0.10.9" });
    expect((await commit(s, agent("0.10.9"))).status).toBe(201);
    expect((await commit(s, agent("0.11.0"))).status).not.toBe(426);
    expect((await commit(s, agent("0.12.0-b.1"))).status).not.toBe(426);
  });

  it("main with a single release: that release is the floor", async () => {
    await publish("0.11.0", true);
    const s = await setup();
    expect((await commit(s, agent("0.11.0-b.5"))).status).toBe(426);
    expect((await commit(s, agent("0.11.0"))).status).not.toBe(426);
  });

  it("unknown user agent (0.10.x sends foxsync-agent/0) is too old once the floor is a 0.11 build or newer", async () => {
    await publish("0.11.0", true);
    const s = await setup();
    for (const ua of ["foxsync-agent/0", null, "curl/8"]) expect((await commit(s, ua)).status).toBe(426);
  });

  it("with only 0.10.9 published, a 0.10.x computer (unknown user agent) is not frozen: its update target is what it runs", async () => {
    await publish("0.10.9", true);
    const s = await setup();
    for (const ua of ["foxsync-agent/0", null, "Go-http-client/1.1"]) expect((await commit(s, ua)).status).not.toBe(426);
    expect((await commit(s, agent("0.10.8"))).status).toBe(426); // a known older version still has 0.10.9 to update to
  });

  it("0.10.9 and 0.11.0 published: a 0.10.x computer (floor 0.10.9) is refused once it is served 0.11.0, and allowed while it cannot be", async () => {
    await publish("0.10.9", true);
    await publish("0.11.0");
    const s = await setup();
    // 0.11.0 has no Linux-only manifest: a 0.10.x computer is still served the legacy 0.10.9, so there is nothing to update to
    for (const ua of ["foxsync-agent/0", "Go-http-client/1.1"]) expect((await commit(s, ua)).status).not.toBe(426);
    await publishLinux("0.11.0");
    for (const ua of ["foxsync-agent/0", "Go-http-client/1.1"]) expect((await commit(s, ua)).status).toBe(426);
    expect((await commit(s, agent("0.10.9"))).status).not.toBe(426); // a known version is judged by the floor
  });

  it("beta: the floor is the newest published beta", async () => {
    await publish("0.11.0", true);
    await publish("0.12.0-b.4");
    await publish("0.12.0-b.5");
    expect((await setServer("beta")).status).toBe(200);
    const s = await setup();
    expect(await jsonOf(await commit(s, agent("0.12.0-b.4")))).toEqual({ error: "agent_too_old", min_version: "0.12.0-b.5" });
    expect((await commit(s, agent("0.11.0"))).status).toBe(426);
    expect((await commit(s, agent("0.12.0-b.5"))).status).toBe(201);
  });

  it("the account's channel override picks the floor", async () => {
    await publish("0.10.9", true);
    await publish("0.11.0");
    await publish("0.12.0-b.2");
    const s = await setup();
    const acc = (await jsonOf(await call("/api/me", { token: s.dev.access }))).account.id;
    expect((await call(`/app/api/admin/accounts/${acc}/update-channel`, { method: "PUT", as: ADMIN, json: { channel: "beta" } })).status).toBe(200);
    resetTargetCache();
    expect((await commit(s, agent("0.11.0"))).status).toBe(426);
    expect((await commit(s, agent("0.12.0-b.2"))).status).toBe(201);
  });

  it("an unknown agent is judged by the SERVER's channel even when its account is overridden to beta (it sends no channel header)", async () => {
    await publish("0.10.9", true);
    await publish("0.12.0-b.2");
    await publishLinux("0.12.0-b.2");
    const s = await setup();
    const acc = (await jsonOf(await call("/api/me", { token: s.dev.access }))).account.id;
    expect((await call(`/app/api/admin/accounts/${acc}/update-channel`, { method: "PUT", as: ADMIN, json: { channel: "beta" } })).status).toBe(200);
    resetTargetCache();
    // main serves it 0.10.9: nothing to update to, so it must not be frozen
    for (const ua of ["foxsync-agent/0", "Go-http-client/1.1"]) expect((await commit(s, ua)).status).not.toBe(426);
    const o = await jsonOf(await call("/app/api/overview", { as: s.dev.email }));
    expect(o.devices.find((d: { id: string }) => d.id === s.dev.deviceId).too_old_to_sync).toBe(false);
  });

  it("an administrator can pick an older published main release as the floor", async () => {
    await publish("0.10.8");
    await publish("0.10.9", true);
    await publish("0.11.0");
    const s = await setup();
    expect((await commit(s, agent("0.10.8"))).status).toBe(426);
    expect((await setMin("0.10.8")).status).toBe(200);
    expect((await commit(s, agent("0.10.8"))).status).toBe(201);
    expect((await commit(s, agent("0.10.7"))).status).toBe(426);
    // a version that is not published, or not a plain release, is refused; null restores the default
    expect((await setMin("0.9.0")).status).toBe(404);
    await publish("0.12.0-b.1");
    expect((await setMin("0.12.0-b.1")).status).toBe(400);
    expect((await setMin(null)).status).toBe(200);
    expect((await commit(s, agent("0.10.8"))).status).toBe(426);
  });

  it("a version lock lowers the floor to the locked version, never raises it", async () => {
    await publish("0.10.8");
    await publish("0.10.9", true);
    await publish("0.11.0");
    const s = await setup();
    expect((await lock("0.10.8")).status).toBe(200);
    expect((await commit(s, agent("0.10.8"))).status).toBe(201);
    expect((await commit(s, agent("0.10.7"))).status).toBe(426);
    expect((await lock("0.11.0")).status).toBe(200);
    expect((await commit(s, agent("0.10.9"))).status).not.toBe(426);
    expect((await commit(s, agent("0.10.8"))).status).toBe(426);
  });

  it("only commit routes are refused: reads, blobs, manifest and enrolment keep working", async () => {
    await publish("0.11.0", true);
    const s = await setup();
    const h = { "user-agent": "foxsync-agent/0" };
    expect((await commit(s, "foxsync-agent/0")).status).toBe(426);
    for (const p of ["/api/me", "/api/profiles", "/api/overview", "/api/sync-config", `/api/profiles/${s.pid}/layers/common/head`])
      expect((await call(p, { token: s.dev.access, headers: h })).status).toBe(200);
    const blob = await putBlob(s.dev as never);
    expect((await call(`/api/blobs/${blob}`, { token: s.dev.access, headers: h })).status).toBe(200);
    expect((await call("/agent/manifest.json", { headers: h })).status).toBe(200);
    expect((await enrollDevice()).access).toBeTruthy();
  });

  it("developer builds (-dev) are exempt", async () => {
    await publish("0.11.0", true);
    const s = await setup();
    expect((await commit(s, agent("0.2.0-dev"))).status).toBe(201);
  });

  it("the admin overview reports the floors and which computers are too old", async () => {
    await publish("0.10.9", true);
    await publish("0.11.0");
    await publish("0.12.0-b.1");
    const s = await setup();
    await call("/api/me", { token: s.dev.access, headers: { "user-agent": agent("0.10.0") } });
    const t = await jsonOf(await call("/app/api/admin/update-target", { as: ADMIN }));
    expect(t.commit_floor).toMatchObject({ main: "0.10.9", beta: "0.12.0-b.1", main_default: "0.10.9", main_chosen: null });
    expect(t.commit_floor.main_options).toEqual(["0.11.0", "0.10.9"]);
    const o = await jsonOf(await call("/app/api/overview", { as: s.dev.email }));
    expect(o.commit_floor).toBe("0.10.9");
    expect(o.devices.find((d: { id: string }) => d.id === s.dev.deviceId).too_old_to_sync).toBe(true);
  });
});
