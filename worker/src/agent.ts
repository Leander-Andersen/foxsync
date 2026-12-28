import { releasePubkeyFor } from "./install";
import { KEEP_NEWEST, compareVersions, effectiveTarget, systemOf, verifiedRelease, withTargetHeaders, type Channel, type Effective } from "./target";
import { ensureSchema } from "./schema";
import { HttpError } from "./util";

const VERSION_RE = /^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]{1,32})?$/;
const FILE_RE = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/;

const MAX_MANIFEST_BYTES = 64 * 1024;
let pubkeyOverride: string | null = null;
/** Tests only: verify against this PEM instead of the bundled release key (null restores it). */
export function setReleasePubkeyForTests(pem: string | null): void {
  pubkeyOverride = pem;
  signedCache.clear();
}
async function importEd25519(pem: string): Promise<CryptoKey | null> {
  const m = /-----BEGIN PUBLIC KEY-----([A-Za-z0-9+/=\s]+)-----END PUBLIC KEY-----/.exec(pem);
  if (!m) return null;
  try {
    const der = Uint8Array.from(atob(m[1]!.replace(/\s+/g, "")), (c) => c.charCodeAt(0));
    return await crypto.subtle.importKey("spki", der, { name: "Ed25519" }, false, ["verify"]);
  } catch {
    return null;
  }
}

async function signatureOk(pem: string, sigText: string, data: ArrayBuffer): Promise<boolean> {
  const key = await importEd25519(pem);
  if (!key || !/^[A-Za-z0-9+/=\s]{80,120}$/.test(sigText)) return false;
  try {
    const sig = Uint8Array.from(atob(sigText.replace(/\s+/g, "")), (c) => c.charCodeAt(0));
    return await crypto.subtle.verify({ name: "Ed25519" }, key, sig, data);
  } catch {
    return false;
  }
}

/**
 * A signed file below agent/ as this server checked it: its bytes, its .sig and what R2 says about both. Kept only when
 * the signature verified, only in this isolate's memory (nothing anyone can write to), and for VERIFIED_TTL_MS: within
 * that time a changed or removed object is noticed. Whatever is served or read from a release list comes from these very
 * bytes, so nothing can change between the check and the use.
 */
export interface Signed {
  data: ArrayBuffer;
  sig: ArrayBuffer;
  httpEtag: string;
  sigHttpEtag: string;
}
const signedCache = new Map<string, Signed & { pem: string; at: number }>();
const VERIFIED_TTL_MS = 30_000;

/** Drop what was checked (tests, and after an administrator's action). */
export function resetSigned(): void {
  signedCache.clear();
}

/**
 * Check `base` against its detached signature `base`.sig with the release key bundled into this Worker (the same file the
 * agent embeds). Fails closed: no key, no file, no signature or a bad signature all give null, and none of these is
 * remembered. `fresh` reads R2 again.
 */
export async function signed(env: Env, base = "agent/manifest.json", fresh = false): Promise<Signed | null> {
  const pem = pubkeyOverride ?? releasePubkeyFor(env);
  if (!pem) return null;
  const at = Date.now();
  const hit = signedCache.get(base);
  if (!fresh && hit && hit.pem === pem && at - hit.at < VERIFIED_TTL_MS) return hit;
  const [mo, so] = await Promise.all([env.BLOBS.get(base), env.BLOBS.get(base + ".sig")]);
  if (!mo || !so || mo.size > MAX_MANIFEST_BYTES || so.size > 1024) {
    signedCache.delete(base);
    return null;
  }
  const [data, sig] = await Promise.all([mo.arrayBuffer(), so.arrayBuffer()]);
  if (!(await signatureOk(pem, new TextDecoder().decode(sig), data))) {
    signedCache.delete(base);
    return null;
  }
  const v = { data, sig, httpEtag: mo.httpEtag, sigHttpEtag: so.httpEtag, pem, at };
  signedCache.set(base, v);
  return v;
}

async function legacyVersionOf(env: Env): Promise<string | null> {
  try {
    const o = await signed(env);
    const v = o ? (JSON.parse(new TextDecoder().decode(o.data)) as { version?: unknown }).version : null;
    return typeof v === "string" && VERSION_RE.test(v) ? v : null;
  } catch {
    return null;
  }
}

/**
 * 0.10.x agents refuse a whole manifest when any file in it is not named foxsync-linux-<arch>, so a manifest with the
 * Windows programs stops their updates. Their update check sends Go's default user-agent (Go-http-client/1.1 or /2.0;
 * "foxsync-agent/0" is what their sync requests send). They get the Linux-only manifest every release also signs:
 * agent/<version>/manifest-linux.json (+ .sig). 0.11 and later send foxsync-agent/<version> (<os>; <arch>); the
 * installers (curl, PowerShell) send their own and get the full manifest.
 */
export function isLinuxOnlyAgent(ua: string | null): boolean {
  return ua === "foxsync-agent/0" || /^Go-http-client\//.test(ua ?? "");
}

/**
 * What the "latest manifest" request of an agent is answered with: the manifest file (without .sig), the file that vouches
 * for it and the target announced with it. Shared by serveAgent and the commit floor (which needs the version an agent is
 * actually served, DESIGN section 58).
 */
export async function resolveLatest(env: Env, ua: string | null, channel: Channel | null): Promise<{ base: string; gate: string; target: Effective | undefined }> {
  let base = "agent/manifest.json";
  let gate = "agent/manifest.json";
  let target: Effective | undefined;
  const system = systemOf(ua);
  try {
    await ensureSchema(env);
    target = await effectiveTarget(env, channel, system);
    if (target.version) {
      const own = `agent/${target.version}/manifest.json`;
      if (await signed(env, own)) {
        base = own;
        gate = own;
        if (isLinuxOnlyAgent(ua)) {
          const lin = `agent/${target.version}/manifest-linux.json`;
          if (await signed(env, lin)) {
            base = lin;
            gate = lin;
          } else {
            // no Linux-only manifest for this build: an old agent cannot read the full one, so it keeps the
            // legacy manifest (a plain release, Linux files only) and is told that version
            base = "agent/manifest.json";
            gate = "agent/manifest.json";
            const lv = await legacyVersionOf(env);
            if (lv) target = { ...target, version: lv, rollback: false, source: "default" };
          }
        }
      } else if ((await env.BLOBS.head(own)) && (await env.BLOBS.head(own + ".sig"))) {
        // the target's own manifest does not verify (tampered or half uploaded): serve the legacy one and announce
        // ITS version, so agents are not told to expect a manifest that is not served
        console.error("agent_target_manifest_unverified");
        const lv = await legacyVersionOf(env);
        if (lv) target = { ...target, version: lv, rollback: false, source: "default" };
      }
    }
  } catch {
    target = undefined; // no D1: serve the legacy manifest as before
    base = "agent/manifest.json";
    gate = "agent/manifest.json";
  }
  // fail closed: Windows is never answered with a manifest that has no Windows programs
  // (one that does not verify at all is left to the gate: 503)
  if (system === "windows" && (await verifiedRelease(env, base))?.windows === false) throw new HttpError(404, "not_found");
  return { base, gate, target };
}

export async function serveAgent(env: Env, path: string, ua: string | null = null, channel: Channel | null = null): Promise<Response> {
  const headers = (key: string, size: number, etag: string, cache: string, target?: Effective) => ({
    "content-type": key.endsWith(".json") ? "application/json" : key.endsWith(".sig") ? "text/plain; charset=utf-8" : "application/octet-stream",
    "content-length": String(size),
    etag,
    "cache-control": cache,
    // the latest manifest depends on the channel header and on the user agent (0.10.x get the Linux-only one)
    ...(target ? { vary: "x-foxsync-channel, user-agent" } : {}),
  });
  const unverified = (): never => {
    console.error("agent_manifest_unverified");
    throw new HttpError(503, "release_unverified");
  };
  if (path === "/agent/manifest.json" || path === "/agent/manifest.json.sig") {
    // the manifest of the version the administrator chose (DESIGN section 49); the legacy file while nothing else exists.
    // Answered with the very bytes that were verified.
    const r = await resolveLatest(env, ua, channel);
    const s = (await signed(env, r.gate)) ?? unverified();
    const sig = path.endsWith(".sig");
    const body = sig ? s.sig : s.data;
    const res = new Response(body, { headers: headers(sig ? r.base + ".sig" : r.base, body.byteLength, sig ? s.sigHttpEtag : s.httpEtag, "no-cache", r.target) });
    return r.target ? withTargetHeaders(env, res, r.target) : res;
  }
  const m = /^\/agent\/([^/]+)\/([^/]+)$/.exec(path);
  if (!m || !VERSION_RE.test(m[1]!) || !FILE_RE.test(m[2]!) || m[2]!.includes("..")) {
    throw new HttpError(400, "invalid_path");
  }
  const key = `agent/${m[1]}/${m[2]}`;
  const own = `agent/${m[1]}/manifest.json`;
  // Nothing from agent/ is served unless the manifest that vouches for it carries a valid signature (fail closed, no bypass):
  // the version's own, or the legacy one for a version that has none.
  if (!(await signed(env, own))) {
    if (m[2] === "manifest.json" || m[2] === "manifest.json.sig" || (await env.BLOBS.head(own)) || !(await signed(env))) unverified();
  }
  const obj = await env.BLOBS.get(key);
  if (!obj) throw new HttpError(404, "not_found");
  return new Response(obj.body, { headers: headers(key, obj.size, obj.httpEtag, "public, max-age=31536000, immutable") });
}

let published: { v: string | null; at: number } | null = null;
const PUBLISHED_TTL_MS = 5 * 60_000;

/** The currently published release version (R2 agent/manifest.json), cached in this isolate for a few minutes. null when missing or unreadable. */
export async function publishedVersion(env: Env, now = Date.now()): Promise<string | null> {
  if (published && now - published.at < PUBLISHED_TTL_MS) return published.v;
  let v: string | null = null;
  try {
    const obj = await env.BLOBS.get("agent/manifest.json");
    if (obj && obj.size <= 64 * 1024) {
      const m = JSON.parse(await obj.text()) as { version?: unknown };
      if (typeof m.version === "string" && VERSION_RE.test(m.version)) v = m.version;
    }
  } catch {
    v = null;
  }
  published = { v, at: now };
  return v;
}

/** Tests only. */
export function resetPublishedVersion(): void {
  published = null;
}

/** Old releases are only removed once they have been out of the manifest this long (an upload in progress is never touched). */
export const OLD_RELEASE_GRACE_MS = 24 * 3600 * 1000;

/**
 * Daily: delete agent/<version>/ objects of old versions. Kept: the version in the legacy manifest, the update target
 * (set or default) and the KEEP_NEWEST newest versions, so an administrator can still pick a recent one or roll back.
 * Does nothing unless the legacy manifest verifies, so a broken or half-finished upload never causes deletions, and
 * skips objects younger than the grace period.
 */
export async function pruneOldReleases(env: Env, now: number): Promise<number> {
  const mo = await signed(env, "agent/manifest.json", true);
  if (!mo) return 0;
  let current: string;
  try {
    current = String((JSON.parse(new TextDecoder().decode(mo.data)) as { version?: unknown }).version ?? "");
  } catch {
    return 0;
  }
  if (!VERSION_RE.test(current)) return 0;
  const keep = new Set<string>([current]);
  try {
    // what either system is served stays
    for (const t of [await effectiveTarget(env), await effectiveTarget(env, null, "windows")]) {
      if (t.version) keep.add(t.version);
      if (t.default_version) keep.add(t.default_version);
      if (t.beta_version) keep.add(t.beta_version);
    }
  } catch {
    return 0; // cannot tell the target: delete nothing
  }
  const all = new Set<string>();
  let cur: string | undefined;
  do {
    const page = await env.BLOBS.list({ prefix: "agent/", cursor: cur });
    for (const o of page.objects) {
      const m = /^agent\/([^/]+)\/[^/]+$/.exec(o.key);
      if (m && VERSION_RE.test(m[1]!)) all.add(m[1]!);
    }
    cur = page.truncated ? page.cursor : undefined;
  } while (cur);
  [...all].sort((a, b) => compareVersions(b, a)).slice(0, KEEP_NEWEST).forEach((v) => keep.add(v));
  let deleted = 0;
  let cursor: string | undefined;
  do {
    const page = await env.BLOBS.list({ prefix: "agent/", cursor });
    const doomed = page.objects
      .filter((o) => {
        const m = /^agent\/([^/]+)\/[^/]+$/.exec(o.key);
        return !!m && !keep.has(m[1]!) && now - o.uploaded.getTime() > OLD_RELEASE_GRACE_MS;
      })
      .map((o) => o.key);
    if (doomed.length) {
      await env.BLOBS.delete(doomed);
      deleted += doomed.length;
    }
    cursor = page.truncated ? page.cursor : undefined;
  } while (cursor);
  return deleted;
}
