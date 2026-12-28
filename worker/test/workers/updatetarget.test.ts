import { env } from "cloudflare:workers";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { OLD_RELEASE_GRACE_MS, pruneOldReleases, setReleasePubkeyForTests } from "../../src/agent";
import { compareVersions, resetTargetCache, versionFromUserAgent } from "../../src/target";
import { ADMIN, call, enrollDevice, freshEmail, jsonOf } from "./helpers";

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

/** Publish agent/<v>/manifest.json (+ sig); `legacy` also writes the old agent/manifest.json. */
async function publish(v: string, opts: { legacy?: boolean; min?: string } = {}) {
  const manifest = JSON.stringify({ version: v, files: {}, ...(opts.min ? { min_version: opts.min } : {}) });
  const sig = await sign(manifest);
  await env.BLOBS.put(`agent/${v}/manifest.json`, manifest);
  await env.BLOBS.put(`agent/${v}/manifest.json.sig`, sig);
  await env.BLOBS.put(`agent/${v}/foxsync-linux-amd64`, "BIN" + v);
  if (opts.legacy) {
    await env.BLOBS.put("agent/manifest.json", manifest);
    await env.BLOBS.put("agent/manifest.json.sig", sig);
  }
}
const served = async (path = "/agent/manifest.json") => {
  const r = await call(path);
  return {
    status: r.status,
    target: r.headers.get("x-foxsync-target"),
    rollback: r.headers.get("x-foxsync-rollback"),
    version: r.status === 200 && path.endsWith(".json") ? (JSON.parse(await r.text()) as { version?: string }).version : undefined,
  };
};
const setTarget = (version: string, rollback?: boolean, as = ADMIN) => call("/app/api/admin/update-target", { method: "PUT", as, json: { version, rollback } });

describe("versions", () => {
  it("orders like the agent", () => {
    expect(compareVersions("0.11.0-b.2", "0.11.0-b.10")).toBeLessThan(0);
    expect(compareVersions("0.11.0", "0.11.0-b.9")).toBeGreaterThan(0);
    expect(compareVersions("0.10.9", "0.11.0-b.1")).toBeLessThan(0);
    expect(compareVersions("1.2.3", "1.2.3")).toBe(0);
  });
  it("reads the version from the user agent", () => {
    expect(versionFromUserAgent("foxsync-agent/0.11.0-b.1 (linux; amd64)")).toBe("0.11.0-b.1");
    expect(versionFromUserAgent("foxsync-agent/0")).toBeNull();
    expect(versionFromUserAgent("curl/8")).toBeNull();
    expect(versionFromUserAgent(null)).toBeNull();
  });
});

describe("the update target", () => {
  it("defaults to the newest plain release, never a test build", async () => {
    await publish("0.10.9", { legacy: true });
    await publish("0.11.0-b.1");
    expect(await served()).toMatchObject({ status: 200, target: "0.10.9", version: "0.10.9" });
    expect((await served("/agent/manifest.json.sig")).target).toBe("0.10.9");
    await publish("0.11.0");
    resetTargetCache();
    expect((await served()).version).toBe("0.11.0");
  });

  it("a legacy-only manifest (nothing else in R2) is the default", async () => {
    const m = '{"version":"0.10.9","files":{}}';
    await env.BLOBS.put("agent/manifest.json", m);
    await env.BLOBS.put("agent/manifest.json.sig", await sign(m));
    expect(await served()).toMatchObject({ status: 200, target: "0.10.9", version: "0.10.9" });
  });

  it("an administrator picks a build: the manifest endpoint and every device response follow", async () => {
    await publish("0.10.9", { legacy: true });
    await publish("0.11.0-b.1", { min: "0.10.9" });
    const dev = await enrollDevice("DESKTOP", freshEmail("adm"));
    const r = await setTarget("0.11.0-b.1");
    expect(r.status).toBe(200);
    expect(await served()).toMatchObject({ target: "0.11.0-b.1", version: "0.11.0-b.1", rollback: null });
    expect((await served("/agent/manifest.json.sig")).status).toBe(200);
    const me = await call("/api/me", { token: dev.access });
    expect(me.headers.get("x-foxsync-target")).toBe("0.11.0-b.1");
    expect((await call("/agent/0.11.0-b.1/foxsync-linux-amd64")).status).toBe(200);
    const o = await jsonOf(await call("/app/api/admin/update-target", { as: ADMIN }));
    expect(o.target).toMatchObject({ version: "0.11.0-b.1", source: "set" });
    expect(o.default_version).toBe("0.10.9");
    expect(o.available.map((a: { version: string }) => a.version)).toEqual(["0.11.0-b.1", "0.10.9"]);
    expect(o.available[0].min_version).toBe("0.10.9");
    expect((await call("/app/api/admin/update-target", { method: "DELETE", as: ADMIN })).status).toBe(200);
    expect((await served()).version).toBe("0.10.9");
  });

  it("marks an explicit roll back", async () => {
    await publish("0.10.9", { legacy: true });
    await publish("0.11.0");
    await setTarget("0.10.9", true);
    expect(await served()).toMatchObject({ target: "0.10.9", rollback: "1", version: "0.10.9" });
    const dev = await enrollDevice("DESKTOP", freshEmail("rb"));
    expect((await call("/api/me", { token: dev.access })).headers.get("x-foxsync-rollback")).toBe("1");
  });

  it("refuses an unpublished version, a bad version and non-administrators", async () => {
    await publish("0.10.9", { legacy: true });
    expect((await setTarget("9.9.9")).status).toBe(404);
    expect((await setTarget("nope")).status).toBe(400);
    expect((await call("/app/api/admin/update-target", { method: "PUT", as: freshEmail("x"), json: { version: "0.10.9" } })).status).toBe(403);
    expect((await call("/app/api/admin/update-target", { as: freshEmail("x") })).status).toBe(403);
  });

  it("falls back to the default when the chosen version disappeared from R2", async () => {
    await publish("0.10.9", { legacy: true });
    await publish("0.11.0-b.1");
    await setTarget("0.11.0-b.1");
    await env.BLOBS.delete(["agent/0.11.0-b.1/manifest.json", "agent/0.11.0-b.1/manifest.json.sig"]);
    resetTargetCache();
    expect((await served()).version).toBe("0.10.9");
    expect((await jsonOf(await call("/app/api/admin/update-target", { as: ADMIN }))).target.stale).toBe(true);
  });

  it("a target whose manifest stopped verifying falls back to the legacy manifest and announces that version", async () => {
    await publish("0.10.9", { legacy: true });
    await publish("0.11.0-b.1");
    await setTarget("0.11.0-b.1");
    await env.BLOBS.put("agent/0.11.0-b.1/manifest.json", '{"version":"0.11.0-b.1","files":{"x":1}}');
    resetTargetCache(); // half a minute on (test/workers/ops.test.ts has the clock)
    expect(await served()).toMatchObject({ status: 200, version: "0.10.9", target: "0.10.9" });
    expect((await call("/agent/0.11.0-b.1/foxsync-linux-amd64")).status).toBe(503);
    expect((await call("/agent/0.11.0-b.1/manifest.json")).status).toBe(503);
  });

  it("a newest plain release whose manifest does not verify is not available and never the default", async () => {
    await publish("0.10.9", { legacy: true });
    await publish("0.11.0");
    await env.BLOBS.put("agent/0.11.0/manifest.json", '{"version":"0.11.0","files":{"x":1}}'); // tampered after signing
    resetTargetCache();
    expect(await served()).toMatchObject({ status: 200, target: "0.10.9", version: "0.10.9" });
    const o = await jsonOf(await call("/app/api/admin/update-target", { as: ADMIN }));
    expect(o.available.map((a: { version: string }) => a.version)).toEqual(["0.10.9"]);
    expect((await setTarget("0.11.0")).status).toBe(404);
    // signed by someone else: also not available
    const other = (await crypto.subtle.generateKey({ name: "Ed25519" }, true, ["sign", "verify"])) as CryptoKeyPair;
    const m = '{"version":"0.12.0","files":{}}';
    await env.BLOBS.put("agent/0.12.0/manifest.json", m);
    await env.BLOBS.put("agent/0.12.0/manifest.json.sig", b64(new Uint8Array(await crypto.subtle.sign({ name: "Ed25519" }, other.privateKey, new TextEncoder().encode(m)))) + "\n");
    // a manifest copied under another version's directory is not that version
    await publish("0.9.0");
    await env.BLOBS.put("agent/0.13.0/manifest.json", await (await env.BLOBS.get("agent/0.9.0/manifest.json"))!.text());
    await env.BLOBS.put("agent/0.13.0/manifest.json.sig", await (await env.BLOBS.get("agent/0.9.0/manifest.json.sig"))!.text());
    resetTargetCache();
    expect((await jsonOf(await call("/app/api/admin/update-target", { as: ADMIN }))).available.map((a: { version: string }) => a.version)).toEqual(["0.10.9", "0.9.0"]);
  });

  it("the effective target is cached briefly per isolate, and an admin change in this isolate shows at once", async () => {
    await publish("0.10.9", { legacy: true });
    await publish("0.11.0-b.1");
    expect((await served()).target).toBe("0.10.9");
    await env.DB.prepare("INSERT INTO update_target (id, version, rollback, updated_at) VALUES (1, '0.11.0-b.1', 0, 1)").run(); // behind this isolate's back
    expect((await served()).target).toBe("0.10.9"); // still the cached answer (at most 30 s old)
    await setTarget("0.11.0-b.1");
    expect((await served()).target).toBe("0.11.0-b.1");
    resetTargetCache();
    expect((await served()).target).toBe("0.11.0-b.1");
  });

  it("the CLI route works for a device of an administrator's account only", async () => {
    await publish("0.10.9", { legacy: true });
    await publish("0.11.0-b.1");
    const admin = await enrollDevice("DESKTOP", ADMIN);
    const plain = await enrollDevice("LAPTOP", freshEmail("pl"));
    expect((await call("/api/admin/update-target", { token: plain.access })).status).toBe(403);
    expect((await call("/api/admin/update-target", { method: "PUT", token: plain.access, json: { version: "0.11.0-b.1" } })).status).toBe(403);
    expect((await call("/api/admin/update-target", { method: "PUT", token: admin.access, json: { version: "0.11.0-b.1" } })).status).toBe(200);
    expect((await jsonOf(await call("/api/admin/update-target", { token: admin.access }))).target.version).toBe("0.11.0-b.1");
    expect((await call("/api/admin/update-target", { method: "DELETE", token: admin.access })).status).toBe(200);
    expect((await jsonOf(await call("/api/admin/update-target", { token: admin.access }))).target.source).toBe("default");
  });
});

describe("versions reported by devices", () => {
  it("are stored from the user agent and shown to the account and in the overview", async () => {
    const email = freshEmail("ver");
    const dev = await enrollDevice("DESKTOP", email);
    const old = await enrollDevice("LAPTOP", email);
    await call("/api/me", { token: dev.access, headers: { "user-agent": "foxsync-agent/0.11.0-b.1 (linux; amd64)" } });
    await call("/api/me", { token: old.access, headers: { "user-agent": "foxsync-agent/0" } });
    type D = { id: string; agent_version: string | null; agent_version_at: number | null };
    const list = (await jsonOf(await call("/app/api/devices", { as: email }))).devices as D[];
    expect(list.find((d) => d.id === dev.deviceId)).toMatchObject({ agent_version: "0.11.0-b.1" });
    expect(list.find((d) => d.id === dev.deviceId)!.agent_version_at).toBeGreaterThan(0);
    expect(list.find((d) => d.id === old.deviceId)!.agent_version).toBeNull();
    const ov = (await jsonOf(await call("/app/api/overview", { as: email }))).devices as D[];
    expect(ov.find((d) => d.id === dev.deviceId)!.agent_version).toBe("0.11.0-b.1");
    await call("/api/me", { token: dev.access, headers: { "user-agent": "foxsync-agent/0.11.0 (linux; amd64)" } });
    const again = (await jsonOf(await call("/app/api/devices", { as: email }))).devices as D[];
    expect(again.find((d) => d.id === dev.deviceId)!.agent_version).toBe("0.11.0");
  });
});

describe("old releases in R2", () => {
  it("pruning keeps the target and the newest versions", async () => {
    for (const v of ["0.9.0", "0.9.1", "0.10.0", "0.10.1", "0.10.2", "0.10.9"]) await publish(v);
    await publish("0.11.0", { legacy: true });
    await setTarget("0.9.0", true); // an explicit roll back target must survive pruning
    const dirs = async () =>
      [...new Set((await env.BLOBS.list({ prefix: "agent/" })).objects.map((o) => /^agent\/([^/]+)\//.exec(o.key)?.[1]).filter(Boolean))].sort();
    expect(await pruneOldReleases(env, Date.now())).toBe(0);
    await pruneOldReleases(env, Date.now() + OLD_RELEASE_GRACE_MS + 60_000);
    expect(await dirs()).toEqual(["0.10.1", "0.10.2", "0.10.9", "0.11.0", "0.9.0"]);
  });
});

describe("0.10.x agents and the Windows programs", () => {
  // what 0.10.9's ParseManifest accepts as a file name; any other name makes it refuse the whole manifest
  const OLD_FILE_RE = /^foxsync-linux-[a-z0-9]{1,16}$/;
  const OLD_UA = "Go-http-client/1.1"; // what 0.10.9's update check sends (no user-agent of its own)
  const NEW_UA = "foxsync-agent/0.11.0-b.1 (windows; amd64)";
  const sha = "a".repeat(64);
  const full = (v: string) =>
    JSON.stringify({
      version: v,
      files: {
        "foxsync-linux-amd64": { sha256: sha, size: 1 },
        "foxsync-windows-amd64.exe": { sha256: sha, size: 1 },
        "foxsyncw-windows-amd64.exe": { sha256: sha, size: 1 },
      },
      min_version: "0.10.9",
    });
  const linux = (v: string) => JSON.stringify({ version: v, files: { "foxsync-linux-amd64": { sha256: sha, size: 1 } }, min_version: "0.10.9" });
  async function put(base: string, text: string) {
    await env.BLOBS.put(base, text);
    await env.BLOBS.put(base + ".sig", await sign(text));
  }
  const get = async (ua: string, path = "/agent/manifest.json") => {
    const r = await call(path, { headers: { "user-agent": ua } });
    return { status: r.status, target: r.headers.get("x-foxsync-target"), text: await r.text() };
  };
  const oldAgentAccepts = (text: string) => Object.keys((JSON.parse(text) as { files: object }).files).every((n) => OLD_FILE_RE.test(n));

  it("an old agent gets the signed Linux-only manifest of the target; a new one the full manifest", async () => {
    await publish("0.10.9", { legacy: true });
    await put("agent/0.11.0-b.1/manifest.json", full("0.11.0-b.1"));
    await put("agent/0.11.0-b.1/manifest-linux.json", linux("0.11.0-b.1"));
    expect((await setTarget("0.11.0-b.1")).status).toBe(200);
    resetTargetCache();

    const o = await get(OLD_UA);
    expect(o.status).toBe(200);
    expect(oldAgentAccepts(o.text)).toBe(true);
    expect(JSON.parse(o.text).version).toBe("0.11.0-b.1");
    expect((await get(OLD_UA, "/agent/manifest.json.sig")).text).toBe(await sign(linux("0.11.0-b.1")));

    const n = await get(NEW_UA);
    expect(n.text).toBe(full("0.11.0-b.1"));
    expect((await get(NEW_UA, "/agent/manifest.json.sig")).text).toBe(await sign(full("0.11.0-b.1")));
    for (const ua of ["Go-http-client/2.0", "foxsync-agent/0"]) expect(oldAgentAccepts((await get(ua)).text)).toBe(true);
    // the installers (curl, PowerShell) get the full manifest too
    expect((await get("WindowsPowerShell/5.1")).text).toBe(full("0.11.0-b.1"));
  });

  it("without a Linux-only manifest an old agent stays on the legacy release instead of failing", async () => {
    await publish("0.10.9", { legacy: true });
    await put("agent/0.11.0-b.1/manifest.json", full("0.11.0-b.1"));
    expect((await setTarget("0.11.0-b.1")).status).toBe(200);
    resetTargetCache();
    const o = await get(OLD_UA);
    expect(o.status).toBe(200);
    expect(oldAgentAccepts(o.text)).toBe(true);
    expect(JSON.parse(o.text).version).toBe("0.10.9");
    expect(o.target).toBe("0.10.9");
    expect((await get(OLD_UA, "/agent/manifest.json.sig")).status).toBe(200);
  });
});
