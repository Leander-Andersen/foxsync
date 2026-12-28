/**
 * The installers a person downloads with a browser (DESIGN section 102.6): /agent/setup/<name>. Nothing here needs a
 * login and nothing private is behind it: the same files every computer is served, under names a person understands.
 *
 * Agents and install scripts check a download against the signed sha256 themselves; a browser does not. So the Worker
 * does it: the last piece of a file is only sent once the hash of what went out equals the signed one.
 */
import { resolveLatest, signed } from "./agent";
import { VERSION_RE, type System } from "./target";
import { HttpError, json } from "./util";

const SAFE_ORIGIN = /^https?:\/\/[A-Za-z0-9.\-]+(:[0-9]{1,5})?$/;
const SHA_RE = /^[0-9a-f]{64}$/;
const CODE_RE = /^\{[0-9A-F]{8}(-[0-9A-F]{4}){3}-[0-9A-F]{12}\}$/;
const MAX_FILE = 256 * 1024 * 1024;
const EXE = "foxsyncw-windows-amd64.exe";

/** Route name below /agent/setup/ -> the file in agent/<version>/. The .exe is in manifest.json, the rest in installers.json. */
const FILES = {
  "windows.exe": () => EXE,
  "windows.msi": (v: string) => `foxsync-${v}.msi`,
  // for all users of a computer (a starter): for administrators, not on the pages
  "windows-all-users.msi": (v: string) => `foxsync-all-users-${v}.msi`,
  "linux-amd64.deb": (v: string) => `foxsync_${v}_amd64.deb`,
  "linux-arm64.deb": (v: string) => `foxsync_${v}_arm64.deb`,
  "linux-armhf.deb": (v: string) => `foxsync_${v}_armhf.deb`,
} as const;
type Route = keyof typeof FILES;
const systemOfRoute = (r: Route): System => (r.startsWith("windows") ? "windows" : "linux");

interface Entry {
  /** the object's file name in agent/<version>/ */
  file: string;
  size: number;
  sha256: string;
  product_code?: string;
}

interface Release {
  version: string;
  files: Map<Route, Entry>;
}

type Signed = { kind?: unknown; version?: unknown; files?: Record<string, { size?: unknown; sha256?: unknown; product_code?: unknown }> };

async function signedJson(env: Env, key: string): Promise<Signed> {
  const bytes = (await signed(env, key))?.data;
  if (!bytes) {
    console.error("installer_list_unverified", key);
    throw new HttpError(503, "release_unverified");
  }
  try {
    return (JSON.parse(new TextDecoder().decode(bytes)) ?? {}) as Signed;
  } catch {
    throw new HttpError(503, "release_unverified");
  }
}

/** The version a computer of this system without a channel of its own is served. */
async function servedVersion(env: Env, system: System): Promise<string> {
  const r = await resolveLatest(env, system === "windows" ? "foxsync-install (windows)" : null, null).catch((e) => {
    throw e instanceof HttpError && e.status === 404 ? new HttpError(404, "no_installer") : e;
  });
  const v = r.target?.version ?? (await signedJson(env, r.base)).version;
  if (typeof v !== "string" || !VERSION_RE.test(v)) throw new HttpError(404, "no_installer");
  return v;
}

/** What the served version offers, from its two signed lists. 404 no_installer for a version built without installers. */
async function release(env: Env, system: System): Promise<Release> {
  const version = await servedVersion(env, system);
  const dir = `agent/${version}/`;
  if (!(await env.BLOBS.head(dir + "installers.json"))) throw new HttpError(404, "no_installer");
  const [list, manifest] = await Promise.all([signedJson(env, dir + "installers.json"), signedJson(env, dir + "manifest.json")]);
  // a list of another version (copied here) or another kind of file vouches for nothing
  if (list.kind !== "installers" || list.version !== version || manifest.version !== version) {
    console.error("installer_list_wrong", version);
    throw new HttpError(503, "release_unverified");
  }
  const files = new Map<Route, Entry>();
  // a release from before there were two MSIs has one, for all users, under the plain name
  const old = system === "windows" && !list.files?.[FILES["windows-all-users.msi"](version)];
  for (const route of (Object.keys(FILES) as Route[]).filter((r) => systemOfRoute(r) === system)) {
    if (old && route === "windows.msi") continue;
    const file = old && route === "windows-all-users.msi" ? FILES["windows.msi"](version) : FILES[route](version);
    const e = (route === "windows.exe" ? manifest : list).files?.[file];
    if (!e || typeof e.size !== "number" || !Number.isSafeInteger(e.size) || e.size <= 0 || e.size > MAX_FILE) continue;
    if (typeof e.sha256 !== "string" || !SHA_RE.test(e.sha256)) continue;
    const code = typeof e.product_code === "string" && CODE_RE.test(e.product_code) ? e.product_code : undefined;
    files.set(route, { file, size: e.size, sha256: e.sha256, ...(code ? { product_code: code } : {}) });
  }
  return { version, files };
}

/** The server's name as it stands in the setup program's file name: host, and `_port` when it is not the usual one. */
function hostPart(requestUrl: string): string {
  const u = new URL(requestUrl);
  if (!SAFE_ORIGIN.test(u.origin)) throw new HttpError(400, "invalid_origin");
  return u.hostname.replace(/\.+$/, "") + (u.port ? "_" + u.port : "");
}

/** The name the browser saves the file under. The .exe and the MSI for one person carry the address: foxsync reads it
 * from there and shows it before it contacts anything. */
function downloadName(route: Route, e: Entry, requestUrl: string): string {
  return route === "windows.exe" || route === "windows.msi" ? `foxsync-setup-${hostPart(requestUrl)}${route.slice(-4)}` : e.file;
}

/** Objects (key, etag, expected hash) this isolate has read through once and found right. */
const good = new Set<string>();
/** Tests only. */
export function resetCheckedFiles(): void {
  good.clear();
}

/** The body, with its last piece held back until the hash of all of it is the signed one; otherwise it breaks off. */
function checked(body: ReadableStream<Uint8Array>, sha256: string, key: string, onGood: () => void): ReadableStream<Uint8Array> {
  const digest = new crypto.DigestStream("SHA-256");
  const writer = digest.getWriter();
  let held: Uint8Array | null = null;
  return body.pipeThrough(
    new TransformStream<Uint8Array, Uint8Array>({
      async transform(chunk, out) {
        if (!chunk.byteLength) return;
        await writer.write(chunk);
        if (held) out.enqueue(held);
        held = chunk;
      },
      async flush(out) {
        await writer.close();
        const got = [...new Uint8Array(await digest.digest)].map((b) => b.toString(16).padStart(2, "0")).join("");
        if (got !== sha256) {
          console.error("installer_damaged", key);
          throw new Error("installer_damaged");
        }
        onGood();
        if (held) out.enqueue(held);
      },
    }),
  );
}

/**
 * Range requests are not honoured (a part of a file cannot be checked): the answer is the whole file with 200, which HTTP
 * allows, and accept-ranges says so beforehand.
 */
async function serveFile(env: Env, req: Request, rel: Release, route: Route): Promise<Response> {
  const entry = rel.files.get(route);
  if (!entry) throw new HttpError(404, "no_installer");
  const key = `agent/${rel.version}/${entry.file}`;
  const name = downloadName(route, entry, req.url);
  const head = await env.BLOBS.head(key);
  if (!head) throw new HttpError(404, "no_installer");
  if (head.size !== entry.size) {
    console.error("installer_damaged", key);
    throw new HttpError(503, "installer_damaged");
  }
  const headers: Record<string, string> = {
    "content-type": "application/octet-stream",
    "content-disposition": `attachment; filename="${name}"`,
    "content-length": String(entry.size),
    "accept-ranges": "none",
    "cache-control": "no-cache",
    etag: head.httpEtag,
  };
  const known = req.headers.get("if-none-match")?.split(",").map((t) => t.trim().replace(/^W\//, ""));
  if (known?.includes(head.httpEtag)) return new Response(null, { status: 304, headers: { etag: head.httpEtag, "cache-control": "no-cache" } });
  if (req.method === "HEAD") return new Response(null, { headers });

  // the object asked for is the one looked at above, or nothing
  const obj = await env.BLOBS.get(key, { onlyIf: { etagMatches: head.etag } });
  if (!obj || !("body" in obj)) throw new HttpError(503, "installer_damaged");
  const seen = `${key}|${obj.etag}|${entry.sha256}`;
  if (good.has(seen)) return new Response(obj.body, { headers });
  const body = checked(obj.body, entry.sha256, key, () => good.add(seen));
  // FixedLengthStream keeps content-length on a streamed answer, so a download that breaks off is seen as broken
  return new Response(body.pipeThrough(new FixedLengthStream(entry.size)), { headers });
}

/**
 * info.json: the version on offer and, per route, the name, size and hash of the file a browser gets. `windows_version`:
 * Windows is offered another one (the newest release has no Windows programs).
 */
async function info(env: Env, req: Request): Promise<Response> {
  const both = await Promise.allSettled([release(env, "linux"), release(env, "windows")]);
  const [linux, windows] = both.map((r) => (r.status === "fulfilled" ? r.value : null));
  if (!linux && !windows) throw (both[0] as PromiseRejectedResult).reason;
  const files: Record<string, { name: string; size: number; sha256: string; product_code?: string }> = {};
  for (const rel of [linux, windows]) {
    for (const [route, e] of rel?.files ?? []) {
      // only what is really there
      if ((await env.BLOBS.head(`agent/${rel!.version}/${e.file}`))?.size !== e.size) continue;
      files[route] = { name: downloadName(route, e, req.url), size: e.size, sha256: e.sha256, ...(e.product_code ? { product_code: e.product_code } : {}) };
    }
  }
  const version = (linux ?? windows)!.version;
  const res = json({ version, ...(windows && windows.version !== version ? { windows_version: windows.version } : {}), files }, 200, { "cache-control": "no-cache" });
  return req.method === "HEAD" ? new Response(null, res) : res;
}

/**
 * `info.json?page` is what the website asks: "nothing to offer" is a 200 with no files there, because a browser writes
 * every error status into its console.
 */
export async function serveSetup(env: Env, req: Request): Promise<Response> {
  const url = new URL(req.url);
  const name = url.pathname.slice("/agent/setup/".length);
  if (name !== "info.json" && !Object.hasOwn(FILES, name)) throw new HttpError(404, "not_found");
  if (name !== "info.json") return serveFile(env, req, await release(env, systemOfRoute(name as Route)), name as Route);
  try {
    return await info(env, req);
  } catch (e) {
    if (!url.searchParams.has("page") || !(e instanceof HttpError)) throw e;
    return json({ version: null, files: {} }, 200, { "cache-control": "no-cache" });
  }
}
