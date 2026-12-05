import { releasePubkeyFor } from "./install";
import { HttpError } from "./util";

const VERSION_RE = /^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]{1,32})?$/;
const FILE_RE = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/;

const MAX_MANIFEST_BYTES = 64 * 1024;
let pubkeyOverride: string | null = null;
/** Tests only: verify against this PEM instead of the bundled release key (null restores it). */
export function setReleasePubkeyForTests(pem: string | null): void {
  pubkeyOverride = pem;
  verified = null;
}
let verified: { key: string; ok: boolean; at: number } | null = null;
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

/**
 * Check agent/manifest.json in R2 against its detached signature agent/manifest.json.sig with the release key bundled
 * into this Worker (the same file the agent embeds), so the sha256 values that install.sh trusts are anchored here even
 * on hosts without openssl 3. Fails closed: no key, no manifest, no signature or a bad signature all mean "not verified".
 */
export async function manifestVerified(env: Env): Promise<boolean> {
  const pem = pubkeyOverride ?? releasePubkeyFor(env);
  const [mo, so] = await Promise.all([env.BLOBS.get("agent/manifest.json"), env.BLOBS.get("agent/manifest.json.sig")]);
  if (!pem || !mo || !so || mo.size > MAX_MANIFEST_BYTES || so.size > 1024) return false;
  const [manifest, sigText] = await Promise.all([mo.arrayBuffer(), so.text()]);
  const cacheKey = `${mo.etag}|${so.etag}|${pem.length}`;
  const now = Date.now();
  if (verified && verified.key === cacheKey && now - verified.at < VERIFIED_TTL_MS) return verified.ok;
  let ok = false;
  const key = await importEd25519(pem);
  if (key && /^[A-Za-z0-9+/=\s]{80,120}$/.test(sigText)) {
    try {
      const sig = Uint8Array.from(atob(sigText.replace(/\s+/g, "")), (c) => c.charCodeAt(0));
      ok = await crypto.subtle.verify({ name: "Ed25519" }, key, sig, manifest);
    } catch {
      ok = false;
    }
  }
  verified = { key: cacheKey, ok, at: now };
  return ok;
}

export async function serveAgent(env: Env, path: string): Promise<Response> {
  let key: string;
  let cache: string;
  if (path === "/agent/manifest.json") {
    key = "agent/manifest.json";
    cache = "no-cache";
  } else if (path === "/agent/manifest.json.sig") {
    key = "agent/manifest.json.sig";
    cache = "no-cache";
  } else {
    const m = /^\/agent\/([^/]+)\/([^/]+)$/.exec(path);
    if (!m || !VERSION_RE.test(m[1]!) || !FILE_RE.test(m[2]!) || m[2]!.includes("..")) {
      throw new HttpError(400, "invalid_path");
    }
    key = `agent/${m[1]}/${m[2]}`;
    cache = "public, max-age=31536000, immutable";
  }
  // Nothing from agent/ is served unless the published manifest carries a valid signature (fail closed, no bypass).
  if (!(await manifestVerified(env))) {
    console.error("agent_manifest_unverified");
    throw new HttpError(503, "release_unverified");
  }
  const obj = await env.BLOBS.get(key);
  if (!obj) throw new HttpError(404, "not_found");
  return new Response(obj.body, {
    headers: {
      "content-type": key.endsWith(".json") ? "application/json" : key.endsWith(".sig") ? "text/plain; charset=utf-8" : "application/octet-stream",
      "content-length": String(obj.size),
      etag: obj.httpEtag,
      "cache-control": cache,
    },
  });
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
 * Daily: delete every agent/<version>/ object that is not the version in the signed manifest. Only the current release is
 * kept in R2; rollback uses the owner's saved dist/ (DEPLOY.md section 14). Does nothing unless the manifest verifies,
 * so a broken or half-finished upload never causes deletions, and skips objects younger than the grace period.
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
  let deleted = 0;
  let cursor: string | undefined;
  do {
    const page = await env.BLOBS.list({ prefix: "agent/", cursor });
    const doomed = page.objects
      .filter((o) => {
        const m = /^agent\/([^/]+)\/[^/]+$/.exec(o.key);
        return !!m && m[1] !== current && now - o.uploaded.getTime() > OLD_RELEASE_GRACE_MS;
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
