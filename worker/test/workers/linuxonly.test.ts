import { env } from "cloudflare:workers";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { pruneOldReleases, setReleasePubkeyForTests } from "../../src/agent";
import { resetTargetCache } from "../../src/target";
import { ADMIN, call, enrollDevice, freshEmail, jsonOf, newProfile, putBlob, type Dev } from "./helpers";

// A release may hold no Windows programs (DESIGN section 107): Windows stays on the newest release that has them.

let pair: CryptoKeyPair;
const b64 = (u: Uint8Array) => btoa(String.fromCharCode(...u));
const sign = async (text: string) => b64(new Uint8Array(await crypto.subtle.sign({ name: "Ed25519" }, pair.privateKey, new TextEncoder().encode(text)))) + "\n";
const DAY = 86_400_000;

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

const LINUX = ["foxsync-linux-amd64"];
const WINDOWS = ["foxsync-windows-amd64.exe", "foxsyncw-windows-amd64.exe"];
const put = async (key: string, text: string) => {
  await env.BLOBS.put(key, text);
  await env.BLOBS.put(key + ".sig", await sign(text));
};
const entry = (names: string[]) => Object.fromEntries(names.map((n) => [n, { sha256: "a".repeat(64), size: 3 }]));

/** A release as release.sh uploads it; `linuxOnly` = with --linux-only. */
async function publish(v: string, linuxOnly = false) {
  const names = linuxOnly ? LINUX : [...LINUX, ...WINDOWS];
  const debs = [`foxsync_${v}_amd64.deb`];
  const rest = linuxOnly ? debs : [...debs, `foxsync-${v}.msi`];
  await put(`agent/${v}/manifest.json`, JSON.stringify({ version: v, files: entry(names) }));
  await put(`agent/${v}/installers.json`, JSON.stringify({ kind: "installers", version: v, files: entry(rest) }));
  for (const n of [...names, ...rest]) await env.BLOBS.put(`agent/${v}/${n}`, "abc");
  if (!v.includes("-")) await put("agent/manifest.json", JSON.stringify({ version: v, files: entry(LINUX) }));
  resetTargetCache();
}

const B3 = "0.13.0-b.3";
const B4 = "0.13.0-b.4";
const ua = (v: string, os = "windows") => `foxsync-agent/${v} (${os}; amd64)`;
const get = async (path: string, agent: string) => {
  const r = await call(path, { headers: { "user-agent": agent } });
  return { status: r.status, target: r.headers.get("x-foxsync-target"), version: r.ok ? (JSON.parse(await r.text()) as { version: string }).version : undefined };
};
const me = async (d: Dev, agent: string) => (await call("/api/me", { token: d.access, headers: { "user-agent": agent } })).headers.get("x-foxsync-target");
const commit = async (d: Dev, pid: string, agent: string) => {
  const manifest = await putBlob(d, new Uint8Array(64));
  return (await call(`/api/profiles/${pid}/layers/common/commits`, { method: "POST", token: d.access, headers: { "user-agent": agent }, json: { base: null, manifest_blob: manifest, size: 1, blobs: [manifest] } })).status;
};
const beta = () => call("/app/api/admin/update-channel", { method: "PUT", as: ADMIN, json: { channel: "beta" } });
const lock = (version: string) => call("/app/api/admin/update-target", { method: "PUT", as: ADMIN, json: { version, rollback: false } });
const overview = async (d: Dev, agent: string) => (await jsonOf(await call("/api/overview", { token: d.access, headers: { "user-agent": agent } }))).devices.find((x: any) => x.id === d.deviceId);

async function both() {
  await publish("0.12.0");
  await publish(B3);
  await publish(B4, true);
  await beta();
}

describe("a release without Windows programs", () => {
  it("is offered to Linux only; Windows gets the newest with Windows programs", async () => {
    await both();
    expect(await get("/agent/manifest.json", ua("0.12.0", "linux"))).toEqual({ status: 200, target: B4, version: B4 });
    for (const agent of [ua("0.13.0-b.1"), ua(B3), "foxsync-install (windows)"]) {
      expect(await get("/agent/manifest.json", agent)).toEqual({ status: 200, target: B3, version: B3 });
      expect((await call("/agent/manifest.json.sig", { headers: { "user-agent": agent } })).headers.get("x-foxsync-target")).toBe(B3);
    }
    expect(await get("/agent/manifest.json", "curl/8")).toEqual({ status: 200, target: B4, version: B4 });
    const dev = await enrollDevice("DESKTOP", freshEmail("win"));
    expect(await me(dev, ua(B3))).toBe(B3);
    expect(await me(dev, ua(B3, "linux"))).toBe(B4);
    const ps = await (await call("/install.ps1")).text();
    expect(ps).toContain("foxsync-install (windows)");
  });

  it("does not lock a Windows computer out or call it too old; a Linux computer below the minimum is", async () => {
    await both();
    const win = await enrollDevice("Work", freshEmail("win"));
    const pid = await newProfile(win, "Work");
    expect(await commit(win, pid, ua(B3))).toBe(201);
    expect((await overview(win, ua(B3))).too_old_to_sync).toBe(false);
    const lin = await enrollDevice("Shop", freshEmail("lin"));
    expect(await commit(lin, await newProfile(lin, "Shop"), ua(B3, "linux"))).toBe(426);
    expect((await overview(lin, ua(B3, "linux"))).too_old_to_sync).toBe(true);
  });

  it("keeps a plain Linux release off Windows, main channel and legacy manifest included", async () => {
    await publish("0.12.0");
    await publish("0.13.0");
    await publish("0.14.0", true);
    expect((await get("/agent/manifest.json", ua("0.12.0"))).version).toBe("0.13.0");
    expect((await get("/agent/manifest.json", ua("0.12.0", "linux"))).version).toBe("0.14.0");
    const win = await enrollDevice("Work", freshEmail("win"));
    expect(await commit(win, await newProfile(win, "Work"), ua("0.12.0"))).toBe(201);
  });

  it("serves Windows nothing when no release has its programs (fail closed)", async () => {
    await publish("0.14.0", true);
    expect((await get("/agent/manifest.json", ua(B3))).status).toBe(404);
    expect((await get("/agent/manifest.json", ua(B3, "linux"))).version).toBe("0.14.0");
    const dev = await enrollDevice("Work", freshEmail("win"));
    expect(await me(dev, ua(B3))).toBeNull();
    expect((await call("/agent/setup/windows.exe")).status).toBe(404);
    expect((await call("/agent/setup/linux-amd64.deb")).status).toBe(200);
  });

  it("a hand-picked Linux-only version leaves Windows on its newest, and says so", async () => {
    await both();
    await publish("0.13.0-b.5");
    await publish("0.13.0-b.6", true);
    expect((await lock(B4)).status).toBe(200);
    expect((await get("/agent/manifest.json", ua(B3))).version).toBe("0.13.0-b.5");
    expect((await get("/agent/manifest.json", ua(B3, "linux"))).version).toBe(B4);
    const o = await jsonOf(await call("/app/api/admin/update-target", { as: ADMIN }));
    expect(o.target.version).toBe(B4);
    expect(o.windows).toMatchObject({ version: "0.13.0-b.5", lock_without_windows: true });
    expect(o.available.map((a: any) => [a.version, a.windows])).toEqual([["0.13.0-b.6", false], ["0.13.0-b.5", true], [B4, false], [B3, true], ["0.12.0", true]]);
    const ui = await jsonOf(await call("/app/ui-config.json", { as: ADMIN }));
    expect(ui.linux_only).toEqual(["0.13.0-b.6", B4]);
    expect(ui.windows.beta).toBe("0.13.0-b.5");
  });

  it("offers each system its own installers", async () => {
    await both();
    const info = await jsonOf(await call("/agent/setup/info.json"));
    expect(info.version).toBe(B4);
    expect(info.windows_version).toBe(B3);
    expect(info.files["windows.msi"].name).toBe(`foxsync-${B3}.msi`);
    expect(info.files["linux-amd64.deb"].name).toBe(`foxsync_${B4}_amd64.deb`);
  });

  it("is never pruned while Windows is served it", async () => {
    await publish(B3);
    for (let i = 4; i < 12; i++) await publish(`0.13.0-b.${i}`, true);
    await publish("0.13.0", true);
    await pruneOldReleases(env, Date.now() + 2 * DAY);
    expect(await env.BLOBS.head(`agent/${B3}/manifest.json`)).not.toBeNull();
    await beta();
    expect((await get("/agent/manifest.json", ua(B3))).version).toBe(B3);
  });
});
