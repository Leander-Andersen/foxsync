import type { AuditAction } from "./auditActions";

/** Layers: the shared one and one native layer per browser (Firefox family, then the Chromium family). */
export const LAYERS = ["common", "firefox", "waterfox", "chromium", "chrome", "brave", "vivaldi", "edge", "opera", "operagx", "mapped"] as const;
/** Browser families a synced profile can belong to (profiles.family; NULL = gecko). */
export const PROFILE_FAMILIES = ["gecko", "chromium"] as const;
export type Layer = (typeof LAYERS)[number];

export const ULID_RE = /^[0-9A-HJKMNP-TV-Z]{26}$/;
export const HEX64_RE = /^[0-9a-f]{64}$/;

export const MAX_BLOB_BYTES = 10 * 1024 * 1024;
export const MAX_JSON_BYTES = 64 * 1024;
export const MAX_COMMIT_BYTES = 8 * 1024 * 1024;
export const MAX_COMMIT_BLOBS = 100_000;
export const MAX_CHECK_IDS = 1000;
/** The bundle routes (many blobs per request). */
export const MAX_BUNDLE_BLOBS = 64;
export const MAX_BUNDLE_BYTES = 16 * 1024 * 1024;

export class HttpError extends Error {
  constructor(
    public status: number,
    public code: string,
    public extra?: Record<string, unknown>,
  ) {
    super(code);
  }
}

export function json(data: unknown, status = 200, headers: Record<string, string> = {}): Response {
  return new Response(JSON.stringify(data), {
    status,
    headers: { "content-type": "application/json; charset=utf-8", ...headers },
  });
}

export function bad(code: string, status = 400, extra?: Record<string, unknown>): never {
  throw new HttpError(status, code, extra);
}

/** Read a request body with a hard byte cap (does not trust Content-Length alone). */
export async function readBody(req: Request, max: number): Promise<Uint8Array> {
  const cl = req.headers.get("content-length");
  if (cl !== null && (!/^\d+$/.test(cl) || Number(cl) > max)) bad("payload_too_large", 413);
  if (!req.body) return new Uint8Array(0);
  const reader = req.body.getReader();
  const chunks: Uint8Array[] = [];
  let total = 0;
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    total += value.byteLength;
    if (total > max) {
      await reader.cancel().catch(() => {});
      bad("payload_too_large", 413);
    }
    chunks.push(value);
  }
  const out = new Uint8Array(total);
  let off = 0;
  for (const c of chunks) {
    out.set(c, off);
    off += c.byteLength;
  }
  return out;
}

export async function readJson(req: Request, max = MAX_JSON_BYTES): Promise<Record<string, unknown>> {
  const ct = req.headers.get("content-type") ?? "";
  if (!/^application\/json\s*(;|$)/i.test(ct)) bad("unsupported_media_type", 415);
  const raw = await readBody(req, max);
  let v: unknown;
  try {
    v = JSON.parse(new TextDecoder("utf-8", { fatal: true, ignoreBOM: false }).decode(raw));
  } catch {
    bad("invalid_json");
  }
  if (typeof v !== "object" || v === null || Array.isArray(v)) bad("invalid_json");
  return v as Record<string, unknown>;
}

const CTRL_RE = /[\u0000-\u001f\u007f]/;
export function validName(v: unknown, max = 100): string {
  if (typeof v !== "string") bad("invalid_name");
  const s = v.trim();
  if (s.length < 1 || s.length > max || CTRL_RE.test(s)) bad("invalid_name");
  return s;
}

export function parseLayer(v: string): Layer {
  if (!(LAYERS as readonly string[]).includes(v)) bad("invalid_layer");
  return v as Layer;
}

export function parseUlid(v: string | undefined | null, code = "invalid_id"): string {
  if (typeof v !== "string" || !ULID_RE.test(v)) bad(code);
  return v;
}

const B32 = "0123456789ABCDEFGHJKMNPQRSTVWXYZ";
export function ulid(now = Date.now()): string {
  let t = now;
  let ts = "";
  for (let i = 0; i < 10; i++) {
    ts = B32[t % 32]! + ts;
    t = Math.floor(t / 32);
  }
  const r = crypto.getRandomValues(new Uint8Array(16));
  let rs = "";
  for (const b of r) rs += B32[b % 32]!; // 32 divides 256: unbiased
  return ts + rs;
}

export function b64url(bytes: Uint8Array): string {
  let s = "";
  for (const b of bytes) s += String.fromCharCode(b);
  return btoa(s).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

export function b64urlDecode(s: string): Uint8Array {
  const pad = s.length % 4 === 0 ? "" : "=".repeat(4 - (s.length % 4));
  const bin = atob(s.replace(/-/g, "+").replace(/_/g, "/") + pad);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

export function randomToken(prefix: string): string {
  return prefix + b64url(crypto.getRandomValues(new Uint8Array(32)));
}

export async function sha256hex(s: string): Promise<string> {
  const d = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(s));
  let out = "";
  for (const b of new Uint8Array(d)) out += b.toString(16).padStart(2, "0");
  return out;
}

/** Constant-time string comparison. */
export function ctEqual(a: string, b: string): boolean {
  const ea = new TextEncoder().encode(a);
  const eb = new TextEncoder().encode(b);
  let diff = ea.length ^ eb.length;
  const n = Math.max(ea.length, eb.length);
  for (let i = 0; i < n; i++) diff |= (ea[i] ?? 0) ^ (eb[i] ?? 0);
  return diff === 0;
}

export function blobKey(id: string): string {
  return `blobs/${id.slice(0, 2)}/${id}`;
}

// ---- accounts support ----

const EMAIL_RE = /^[a-z0-9.!#$%&'*+/=?^_`{|}~-]{1,64}@[a-z0-9-]+(\.[a-z0-9-]+)*$/;
/** Lower-case and validate an email. Throws 400 `invalid_email`. */
export function normalizeEmail(raw: unknown): string {
  if (typeof raw !== "string") bad("invalid_email");
  const s = raw.trim().toLowerCase();
  if (s.length > 254 || !EMAIL_RE.test(s)) bad("invalid_email");
  return s;
}

/** Non-throwing variant for configuration values. */
export function tryNormalizeEmail(raw: string): string | null {
  const s = raw.trim().toLowerCase();
  return s.length <= 254 && EMAIL_RE.test(s) ? s : null;
}

/**
 * A statement that aborts the whole D1 batch (which then rolls back) when `cond` is false.
 * SQLite raises "integer overflow" for abs(min int64). Put it first in a batch to re-check
 * preconditions atomically with the writes that follow.
 */
export function guard(env: Env, cond: string, ...binds: unknown[]): D1PreparedStatement {
  return env.DB.prepare(`SELECT CASE WHEN (${cond}) THEN 1 ELSE abs(-9223372036854775808) END AS ok`).bind(...binds);
}

/** Run a batch that starts with guard(); a failed guard becomes 409 `conflict_retry`. */
export async function guardedBatch(env: Env, stmts: D1PreparedStatement[]): Promise<D1Result[]> {
  try {
    return await env.DB.batch(stmts);
  } catch (e) {
    if (/integer overflow/i.test(String(e))) throw new HttpError(409, "conflict_retry");
    throw e;
  }
}

/** audit_log insert; never put secrets or key material in `detail`. The action must be listed in auditActions.ts. */
export function auditStmt(env: Env, actor: string, action: AuditAction, target: string | null, detail?: Record<string, unknown>) {
  const now = Date.now();
  return env.DB.prepare("INSERT INTO audit_log (id, at, actor_email, action, target, detail) VALUES (?1, ?2, ?3, ?4, ?5, ?6)").bind(
    ulid(now),
    now,
    actor,
    action,
    target,
    detail ? JSON.stringify(detail) : null,
  );
}

/**
 * CSP for the built GUI (a Preact SPA: one same-origin module script and stylesheet, same-origin fetches). Inline style
 * attributes are used by the views, hence style-src 'unsafe-inline'; scripts stay 'self' only. Clickjacking: frame-ancestors.
 */
export const APP_CSP =
  "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; " +
  "manifest-src 'self'; base-uri 'none'; form-action 'self'; object-src 'none'; frame-ancestors 'none'";
/** Everything else (API, install script, agent files) is never a page: no sources at all, never framed. */
export const PLAIN_CSP = "default-src 'none'; frame-ancestors 'none'";

/** Layers of the Chromium family (every browser layer that is not Firefox or Waterfox). */
export const CHROMIUM_LAYERS: readonly string[] = ["chromium", "chrome", "brave", "vivaldi", "edge", "opera", "operagx", "mapped"];

/** Whether the layer may be written for a profile of the family (profiles.family: NULL / "gecko" or "chromium"). */
export function layerFitsFamily(layer: string, family: string | null): boolean {
  if (layer === "common") return true;
  return CHROMIUM_LAYERS.includes(layer) === (family === "chromium");
}

/**
 * Agents that know the Chromium family are 0.11 and newer (0.11.0-b.N included). An older or unknown agent must not
 * see or write such a profile: it would read its manifests as Firefox ones or commit one over it (DESIGN section 53.1).
 */
export function agentKnowsChromium(version: string | null | undefined): boolean {
  const m = /^(\d+)\.(\d+)\./.exec(version ?? "");
  if (!m) return false;
  const major = Number(m[1]), minor = Number(m[2]);
  return major > 0 || minor >= 11;
}

/** One step of a scheduled job: a failure is logged and the steps after it still run. */
export async function step<T>(name: string, fn: () => Promise<T>, failed: T): Promise<T> {
  try {
    return await fn();
  } catch (e) {
    console.error(`cron step ${name} failed`, e instanceof Error ? e.name + ": " + e.message.slice(0, 200) : typeof e);
    return failed;
  }
}

/** The same line, written only when the statement just before it in the batch changed exactly one row. */
export function auditIfChangedStmt(env: Env, actor: string, action: AuditAction, target: string | null, detail?: Record<string, unknown>) {
  const now = Date.now();
  return env.DB.prepare(
    "INSERT INTO audit_log (id, at, actor_email, action, target, detail) SELECT ?1, ?2, ?3, ?4, ?5, ?6 WHERE changes() = 1",
  ).bind(ulid(now), now, actor, action, target, detail ? JSON.stringify(detail) : null);
}
