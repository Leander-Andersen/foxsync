import { createExecutionContext, env } from "cloudflare:test";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
// @ts-expect-error vite reads the file as text
import releaseGo from "../../../agent/internal/release/release.go?raw";
import { setReleasePubkeyForTests } from "../../src/agent";
import worker from "../../src/index";
import { resetCheckedFiles } from "../../src/setupFiles";
import { resetTargetCache } from "../../src/target";

let pair: CryptoKeyPair;
const b64 = (u: Uint8Array) => btoa(String.fromCharCode(...u));
const sign = async (text: string) => b64(new Uint8Array(await crypto.subtle.sign({ name: "Ed25519" }, pair.privateKey, new TextEncoder().encode(text)))) + "\n";
const sha = async (b: Uint8Array) => [...new Uint8Array(await crypto.subtle.digest("SHA-256", b))].map((x) => x.toString(16).padStart(2, "0")).join("");
/** Bytes that differ everywhere, so a cut or swapped piece shows. */
const content = (seed: number, size: number) => Uint8Array.from({ length: size }, (_, i) => (i * 31 + seed + (i >> 8)) & 0xff);
const CODE = "{A033DB38-8D98-51E5-B449-48A3ADCD22F6}";
const V = "0.13.0";
const names = (v: string) => ({
  "windows.exe": "foxsyncw-windows-amd64.exe",
  "windows.msi": `foxsync-${v}.msi`,
  "windows-all-users.msi": `foxsync-all-users-${v}.msi`,
  "linux-amd64.deb": `foxsync_${v}_amd64.deb`,
  "linux-arm64.deb": `foxsync_${v}_arm64.deb`,
  "linux-armhf.deb": `foxsync_${v}_armhf.deb`,
});
type Route = keyof ReturnType<typeof names>;
const ROUTES = Object.keys(names(V)) as Route[];
let bytes: Record<Route, Uint8Array>;

async function put(key: string, text: string) {
  await env.BLOBS.put(key, text);
  await env.BLOBS.put(key + ".sig", await sign(text));
}

/** A release as release.sh uploads it: the files, installers.json and manifest.json, each list signed. */
async function publish(v: string, opts: { installers?: boolean; legacy?: boolean; list?: object; size?: number } = {}) {
  const n = names(v);
  const entries: Record<string, { sha256: string; size: number; product_code?: string }> = {};
  let i = 0;
  for (const route of ROUTES) {
    bytes[route] = content(++i + [...v].reduce((a, c) => a * 7 + c.charCodeAt(0), 0), opts.size ?? 2000 + i);
    await env.BLOBS.put(`agent/${v}/${n[route]}`, bytes[route]);
    entries[n[route]] = { sha256: await sha(bytes[route]), size: bytes[route].length, ...(route.endsWith(".msi") ? { product_code: CODE } : {}) };
  }
  const exe = entries[n["windows.exe"]]!;
  delete entries[n["windows.exe"]];
  const manifest = JSON.stringify({ version: v, files: { [n["windows.exe"]]: exe } });
  await put(`agent/${v}/manifest.json`, manifest);
  if (opts.legacy !== false) await put("agent/manifest.json", manifest);
  if (opts.installers !== false) await put(`agent/${v}/installers.json`, JSON.stringify({ kind: "installers", version: v, files: entries, ...opts.list }));
}

beforeEach(async () => {
  bytes = {} as Record<Route, Uint8Array>;
  resetTargetCache();
  resetCheckedFiles();
  const old = (await env.BLOBS.list({ prefix: "agent/" })).objects.map((o) => o.key);
  if (old.length) await env.BLOBS.delete(old);
  await env.DB.prepare("DELETE FROM update_target").run();
  await env.DB.prepare("DELETE FROM server_settings WHERE key = 'update_channel'").run();
  pair = (await crypto.subtle.generateKey({ name: "Ed25519" }, true, ["sign", "verify"])) as CryptoKeyPair;
  const spki = new Uint8Array((await crypto.subtle.exportKey("spki", pair.publicKey)) as ArrayBuffer);
  setReleasePubkeyForTests(`-----BEGIN PUBLIC KEY-----\n${b64(spki)}\n-----END PUBLIC KEY-----`);
});
afterEach(() => setReleasePubkeyForTests(null));

/** A request with no login at all, on a server with the Access bypass off: exactly what a stranger sends. */
async function get(path: string, init: RequestInit & { origin?: string } = {}) {
  const locked = { ...env, DEV_BYPASS_ACCESS: "", ACCESS_AUD: "aud", ACCESS_TEAM_DOMAIN: "team.example.org" } as unknown as Env;
  return worker.fetch(new Request((init.origin ?? "https://foxsync.example.org") + path, init), locked, createExecutionContext());
}
const code = async (r: Response) => ((await r.json()) as { error: string }).error;
const body = async (r: Response) => new Uint8Array(await r.arrayBuffer());

describe("installer downloads", () => {
  it("serves every file whole, with its name and headers, without any login", async () => {
    await publish(V);
    const n = names(V);
    for (const route of ROUTES) {
      // the first download is hashed on the way, the second is not: both are the file
      for (let pass = 0; pass < 2; pass++) {
        const r = await get("/agent/setup/" + route);
        expect(r.status).toBe(200);
        expect(r.headers.get("content-disposition")).toBe(`attachment; filename="${route === "windows.exe" || route === "windows.msi" ? "foxsync-setup-foxsync.example.org" + route.slice(-4) : n[route]}"`);
        expect(r.headers.get("content-type")).toBe("application/octet-stream");
        expect(r.headers.get("x-content-type-options")).toBe("nosniff");
        expect(r.headers.get("cache-control")).toBe("no-cache");
        expect(r.headers.get("content-length")).toBe(String(bytes[route].length));
        expect(r.headers.get("etag")).toBeTruthy();
        expect(await body(r)).toEqual(bytes[route]);
      }
    }
    expect((await get("/app/api/session")).status).toBe(401); // the same requester gets nothing else
  });

  it("puts the address the person used into the setup program's name", async () => {
    await publish(V);
    const name = async (origin: string) => (await get("/agent/setup/windows.exe", { origin, method: "HEAD" })).headers.get("content-disposition");
    const want = (host: string) => `attachment; filename="foxsync-setup-${host}.exe"`;
    expect(await name("https://sync.example.org:8443")).toBe(want("sync.example.org_8443"));
    expect(await name("https://sync.example.org:443")).toBe(want("sync.example.org"));
    expect(await name("https://Sync.Example.ORG")).toBe(want("sync.example.org"));
    expect(await name("https://sync.example.org.")).toBe(want("sync.example.org"));
    expect(await name("https://bücher.example.org")).toBe(want("xn--bcher-kva.example.org"));
    expect(await name("http://127.0.0.1:8787")).toBe(want("127.0.0.1_8787"));
    for (const origin of ["https://[::1]", "https://a_b.example.org", 'https://a%22b.example.org']) {
      const r = await get("/agent/setup/windows.exe", { origin }).catch(() => null);
      if (r) expect([r.status, await code(r)]).toEqual([400, "invalid_origin"]);
    }
  });

  it("answers HEAD with the same headers and no body", async () => {
    await publish(V);
    const r = await get("/agent/setup/windows.msi", { method: "HEAD" });
    expect(r.status).toBe(200);
    expect(r.headers.get("content-length")).toBe(String(bytes["windows.msi"].length));
    expect(r.headers.get("content-disposition")).toContain("foxsync-setup-foxsync.example.org.msi");
    expect((await body(r)).length).toBe(0);
  });

  it("sends the whole file for a range request, and says it has no ranges", async () => {
    await publish(V);
    const r = await get("/agent/setup/linux-amd64.deb", { headers: { range: "bytes=10-20" } });
    expect(r.status).toBe(200);
    expect(r.headers.get("accept-ranges")).toBe("none");
    expect(r.headers.get("content-range")).toBeNull();
    expect(await body(r)).toEqual(bytes["linux-amd64.deb"]);
  });

  it("answers 304 to the etag it gave, and the file again once it changed", async () => {
    await publish(V);
    const etag = (await get("/agent/setup/windows.exe", { method: "HEAD" })).headers.get("etag")!;
    const again = await get("/agent/setup/windows.exe", { headers: { "if-none-match": etag } });
    expect(again.status).toBe(304);
    await publish("0.13.1");
    resetTargetCache();
    expect((await get("/agent/setup/windows.exe", { headers: { "if-none-match": etag } })).status).toBe(200);
  });

  it("breaks the download off when a byte in the bucket changed, and never remembers it as good", async () => {
    await publish(V, { size: 300_000 });
    const bad = bytes["windows.msi"].slice();
    bad[1234]! ^= 1;
    await env.BLOBS.put(`agent/${V}/foxsync-${V}.msi`, bad);
    for (let pass = 0; pass < 2; pass++) {
      const r = await get("/agent/setup/windows.msi");
      await expect(r.arrayBuffer()).rejects.toThrow();
    }
    // the file that is right again is served
    await env.BLOBS.put(`agent/${V}/foxsync-${V}.msi`, bytes["windows.msi"]);
    expect(await body(await get("/agent/setup/windows.msi"))).toEqual(bytes["windows.msi"]);
  });

  it("does not trust what it checked before once the object is another", async () => {
    await publish(V);
    await body(await get("/agent/setup/windows.exe"));
    const bad = bytes["windows.exe"].slice();
    bad[0]! ^= 1;
    await env.BLOBS.put(`agent/${V}/foxsyncw-windows-amd64.exe`, bad);
    await expect((await get("/agent/setup/windows.exe")).arrayBuffer()).rejects.toThrow();
  });

  it("refuses a file of another size before sending anything", async () => {
    await publish(V);
    await env.BLOBS.put(`agent/${V}/foxsync-${V}.msi`, "short");
    for (const method of ["GET", "HEAD"]) expect((await get("/agent/setup/windows.msi", { method })).status).toBe(503);
  });

  it("says no_installer for a version built without them, the .exe included", async () => {
    await publish("0.12.0", { installers: false });
    for (const route of [...ROUTES, "info.json"]) {
      const r = await get("/agent/setup/" + route);
      expect([r.status, await code(r)]).toEqual([404, "no_installer"]);
    }
  });

  it("answers the website's question with an empty list, not an error", async () => {
    const r = await get("/agent/setup/info.json?page");
    expect([r.status, await r.json()]).toEqual([200, { version: null, files: {} }]);
  });

  // a release built before there were two MSIs: its one MSI is the one for all users
  it("does not offer an older release's MSI as the one for one person", async () => {
    await publish(V);
    const n = names(V);
    const list = { kind: "installers", version: V, files: { [n["windows.msi"]]: { sha256: await sha(bytes["windows.msi"]), size: bytes["windows.msi"].length } } };
    await put(`agent/${V}/installers.json`, JSON.stringify(list));
    expect((await get("/agent/setup/windows.msi")).status).toBe(404);
    expect(await body(await get("/agent/setup/windows-all-users.msi"))).toEqual(bytes["windows.msi"]);
  });

  it("says no_installer for a missing file and leaves it out of info.json", async () => {
    await publish(V);
    await env.BLOBS.delete(`agent/${V}/foxsync_${V}_armhf.deb`);
    const r = await get("/agent/setup/linux-armhf.deb");
    expect([r.status, await code(r)]).toEqual([404, "no_installer"]);
    const i = (await (await get("/agent/setup/info.json")).json()) as { files: object };
    expect(Object.keys(i.files).sort()).toEqual(["linux-amd64.deb", "linux-arm64.deb", "windows-all-users.msi", "windows.exe", "windows.msi"]);
  });

  it("serves nothing from a list that is unsigned, changed, of another version or of another kind", async () => {
    const refused = async () => {
      resetTargetCache();
      for (const route of ["windows.exe", "windows.msi", "info.json"]) expect((await get("/agent/setup/" + route)).status).toBe(503);
    };
    await publish(V);
    const signed = await (await env.BLOBS.get(`agent/${V}/installers.json`))!.text();
    await env.BLOBS.put(`agent/${V}/installers.json`, signed.replace('"size":2002', '"size":2003'));
    await refused();
    await env.BLOBS.put(`agent/${V}/installers.json`, signed);
    await env.BLOBS.delete(`agent/${V}/installers.json.sig`);
    await refused();
    await publish(V, { list: { version: "0.12.9" } });
    await refused();
    await publish(V, { list: { kind: "manifest" } });
    await refused();
  });

  it("gives the version a computer without a channel gets", async () => {
    const version = async () => {
      resetTargetCache();
      return ((await (await get("/agent/setup/info.json")).json()) as { version: string }).version;
    };
    await publish("0.13.0");
    await publish("0.14.0-b.1", { legacy: false });
    expect(await version()).toBe("0.13.0");
    await env.DB.prepare("INSERT INTO server_settings (key, value, updated_at) VALUES ('update_channel', 'beta', 0)").run();
    expect(await version()).toBe("0.14.0-b.1");
    await env.DB.prepare("INSERT INTO update_target (id, version, rollback, updated_at) VALUES (1, '0.13.0', 0, 0)").run();
    expect(await version()).toBe("0.13.0");
  });

  it("describes each file in info.json", async () => {
    await publish(V);
    const r = await get("/agent/setup/info.json", { origin: "https://sync.example.org:8443" });
    expect(r.headers.get("cache-control")).toBe("no-cache");
    const i = (await r.json()) as { version: string; files: Record<string, object> };
    expect(i.version).toBe(V);
    expect(i.files["windows.exe"]).toEqual({ name: "foxsync-setup-sync.example.org_8443.exe", size: bytes["windows.exe"].length, sha256: await sha(bytes["windows.exe"]) });
    expect(i.files["windows.msi"]).toEqual({ name: "foxsync-setup-sync.example.org_8443.msi", size: bytes["windows.msi"].length, sha256: await sha(bytes["windows.msi"]), product_code: CODE });
    expect((await get("/agent/setup/info.json", { method: "HEAD" })).status).toBe(200);
  });

  it("knows only its six names and only GET and HEAD", async () => {
    await publish(V);
    for (const p of ["", "windows", "windows.exe/", "windows.exe/x", "installers.json", "manifest.json", "constructor", "toString", "..%2Fmanifest.json", "%2e%2e/x", `foxsync-${V}.msi`]) {
      const r = await get("/agent/setup/" + p);
      expect([p, r.status >= 400 && r.status < 500]).toEqual([p, true]);
    }
    for (const method of ["POST", "PUT", "DELETE"]) expect((await get("/agent/setup/windows.exe", { method })).status).toBe(405);
  });

  it("leaves the manifest computers update from as it was: no installer name in it", async () => {
    await publish(V);
    const m = (await (await get("/agent/manifest.json")).json()) as { files: Record<string, object> };
    // the rule of released agents, from their source: one unknown name and a computer stops updating
    const known = new RegExp(/fileRE\s*=\s*regexp\.MustCompile\(`([^`]+)`\)/.exec(releaseGo)![1]!);
    expect(Object.keys(m.files).filter((f) => !known.test(f))).toEqual([]);
    for (const route of ROUTES.slice(1)) expect(known.test(names(V)[route])).toBe(false);
  });
});
