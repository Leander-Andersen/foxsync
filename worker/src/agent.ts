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
  verifiedMap.clear();
}
const verifiedMap = new Map<string, { key: string; ok: boolean; at: number }>();
const VERIFIED_TTL_MS = 30_000;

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
 * A small signed file below agent/: the very bytes that were verified against its .sig with the release key, else null.
 * For callers that go on to read the content, so that nothing can change between the check and the use.
 */
export async function signedBytes(env: Env, base: string): Promise<ArrayBuffer | null> {
  const pem = pubkeyOverride ?? releasePubkeyFor(env);
  const [mo, so] = await Promise.all([env.BLOBS.get(base), env.BLOBS.get(base + ".sig")]);
  if (!pem || !mo || !so || mo.size > MAX_MANIFEST_BYTES || so.size > 1024) return null;
  const [data, sigText] = await Promise.all([mo.arrayBuffer(), so.text()]);
  return (await signatureOk(pem, sigText, data)) ? data : null;
}

/**
 * Check agent/manifest.json in R2 against its detached signature agent/manifest.json.sig with the release key bundled
 * into this Worker (the same file the agent embeds), so the sha256 values that install.sh trusts are anchored here even
 * on hosts without openssl 3. Fails closed: no key, no manifest, no signature or a bad signature all mean "not verified".
 */
export async function manifestVerified(env: Env, base = "agent/manifest.json"): Promise<boolean> {
  const pem = pubkeyOverride ?? releasePubkeyFor(env);
  const [mo, so] = await Promise.all([env.BLOBS.get(base), env.BLOBS.get(base + ".sig")]);
  if (!pem || !mo || !so || mo.size > MAX_MANIFEST_BYTES || so.size > 1024) return false;
  const [manifest, sigText] = await Promise.all([mo.arrayBuffer(), so.text()]);
  const cacheKey = `${mo.etag}|${so.etag}|${pem.length}`;
  const now = Date.now();
  const hit = verifiedMap.get(base);
  if (hit && hit.key === cacheKey && now - hit.at < VERIFIED_TTL_MS) return hit.ok;
  const ok = await signatureOk(pem, sigText, manifest);
  verifiedMap.set(base, { key: cacheKey, ok, at: now });
  return ok;
}

async function legacyVersionOf(env: Env): Promise<string | null> {
  if (!(await manifestVerified(env))) return null;
  try {
    const o = await env.BLOBS.get("agent/manifest.json");
    const v = o ? (JSON.parse(await o.text()) as { version?: unknown }).version : null;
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
      if ((await env.BLOBS.head(own)) && (await env.BLOBS.head(own + ".sig"))) {
        if (await manifestVerified(env, own)) {
          base = own;
          gate = own;
          if (isLinuxOnlyAgent(ua)) {
            const lin = `agent/${target.version}/manifest-linux.json`;
            if (await manifestVerified(env, lin)) {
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
        } else {
          // the target's own manifest does not verify (tampered or half uploaded): serve the legacy one and announce
          // ITS version, so agents are not told to expect a manifest that is not served
          console.error("agent_target_manifest_unverified");
          const lv = await legacyVersionOf(env);
          if (lv) target = { ...target, version: lv, rollback: false, source: "default" };
        }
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
  let key: string;
  let cache: string;
  let gate = "agent/manifest.json";
  let target: Effective | undefined;
  if (path === "/agent/manifest.json" || path === "/agent/manifest.json.sig") {
    // the manifest of the version the administrator chose (DESIGN section 49); the legacy file while nothing else exists
    cache = "no-cache";
    const r = await resolveLatest(env, ua, channel);
    target = r.target;
    gate = r.gate;
    key = path.endsWith(".sig") ? r.base + ".sig" : r.base;
  } else {
    const m = /^\/agent\/([^/]+)\/([^/]+)$/.exec(path);
    if (!m || !VERSION_RE.test(m[1]!) || !FILE_RE.test(m[2]!) || m[2]!.includes("..")) {
      throw new HttpError(400, "invalid_path");
    }
    key = `agent/${m[1]}/${m[2]}`;
    cache = "public, max-age=31536000, immutable";
    const own = `agent/${m[1]}/manifest.json`;
    if (m[2] === "manifest.json" || m[2] === "manifest.json.sig") gate = own;
    else if (await env.BLOBS.head(own)) gate = own;
  }
  // Nothing from agent/ is served unless the manifest that vouches for it carries a valid signature (fail closed, no bypass).
  if (!(await manifestVerified(env, gate))) {
    console.error("agent_manifest_unverified");
    throw new HttpError(503, "release_unverified");
  }
  const obj = await env.BLOBS.get(key);
  if (!obj) throw new HttpError(404, "not_found");
  const res = new Response(obj.body, {
    headers: {
      "content-type": key.endsWith(".json") ? "application/json" : key.endsWith(".sig") ? "text/plain; charset=utf-8" : "application/octet-stream",
      "content-length": String(obj.size),
      etag: obj.httpEtag,
      "cache-control": cache,
      // the latest manifest depends on the channel header and on the user agent (0.10.x get the Linux-only one)
      ...(target ? { vary: "x-foxsync-channel, user-agent" } : {}),
    },
  });
  return target ? withTargetHeaders(env, res, target) : res;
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
  if (!(await manifestVerified(env))) return 0;
  const mo = await env.BLOBS.get("agent/manifest.json");
  if (!mo) return 0;
  let current: string;
  try {
    current = String((JSON.parse(await mo.text()) as { version?: unknown }).version ?? "");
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
