import { HttpError } from "./util";

const VERSION_RE = /^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]{1,32})?$/;
const FILE_RE = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/;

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
