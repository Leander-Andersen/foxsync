import { HttpError, b64urlDecode, normalizeEmail } from "./util";

interface Jwk {
  kid: string;
  kty: string;
  n: string;
  e: string;
}
interface JwksCache {
  domain: string;
  fetchedAt: number;
  keys: Map<string, CryptoKey>;
}

let cache: JwksCache | null = null;
let lastRefetch = 0;
const JWKS_TTL_MS = 10 * 60 * 1000;
const REFETCH_MIN_MS = 60 * 1000;

const DOMAIN_RE = /^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$/i;
const DEV_HOSTS = new Set(["localhost", "127.0.0.1", "[::1]"]);

/** The value DEV_BYPASS_LOCAL_ONLY must have for the bypass to work (WS-15). Never set in wrangler.toml. */
export const DEV_BYPASS_CONFIRM = "this-is-a-local-dev-server";

/**
 * Three independent guards: both variables must agree, and ACCESS_AUD must be empty (a real deployment always has it). DEV_BYPASS_ACCESS alone (one mistaken edit or "wrangler deploy --var") does nothing: the
 * second, independent variable exists only in the test setups (worker/vitest.config.ts, agent/scripts/e2e-worker.sh,
 * worker/.dev.vars) and is not in wrangler.toml. The request hostname is checked on top of that (verifyAccess).
 */
export function devBypassEnabled(env: Env): boolean {
  return env.DEV_BYPASS_ACCESS === "true" && env.DEV_BYPASS_LOCAL_ONLY === DEV_BYPASS_CONFIRM && !env.ACCESS_AUD;
}

/** Test helper. */
export function resetAccessCache(): void {
  cache = null;
  lastRefetch = 0;
}

async function loadKeys(domain: string, force: boolean): Promise<Map<string, CryptoKey>> {
  const now = Date.now();
  if (cache && cache.domain === domain && now - cache.fetchedAt < JWKS_TTL_MS && !force) return cache.keys;
  if (force && now - lastRefetch < REFETCH_MIN_MS && cache && cache.domain === domain) return cache.keys;
  lastRefetch = now;
  const res = await fetch(`https://${domain}/cdn-cgi/access/certs`, { headers: { accept: "application/json" } });
  if (!res.ok) throw new HttpError(503, "access_certs_unavailable");
  const body = (await res.json()) as { keys?: Jwk[] };
  const keys = new Map<string, CryptoKey>();
  for (const k of body.keys ?? []) {
    if (k.kty !== "RSA" || !k.kid || !k.n || !k.e) continue;
    try {
      keys.set(
        k.kid,
        await crypto.subtle.importKey(
          "jwk",
          { kty: "RSA", n: k.n, e: k.e, alg: "RS256", ext: true },
          { name: "RSASSA-PKCS1-v1_5", hash: "SHA-256" },
          false,
          ["verify"],
        ),
      );
    } catch {
      /* skip malformed key */
    }
  }
  cache = { domain, fetchedAt: now, keys };
  return keys;
}

function unauthorized(code = "unauthorized"): never {
  throw new HttpError(401, code);
}

function parsePart(s: string): Record<string, unknown> {
  try {
    const v = JSON.parse(new TextDecoder().decode(b64urlDecode(s)));
    if (typeof v !== "object" || v === null || Array.isArray(v)) unauthorized();
    return v as Record<string, unknown>;
  } catch {
    return unauthorized();
  }
}

export interface AccessIdentity {
  email: string; // lower-case, verified by Cloudflare Access
  sub: string | null;
}

/**
 * Verifies the request carries a valid Cloudflare Access JWT and returns the identity.
 * Throws HttpError 503 when Access is not configured, 401 when the JWT is bad.
 * Dev bypass (loopback hosts only): the email comes from X-Dev-Email, default dev@localhost.
 */
export async function verifyAccess(req: Request, env: Env): Promise<AccessIdentity> {
  const host = new URL(req.url).hostname;
  if (devBypassEnabled(env) && DEV_HOSTS.has(host)) {
    const raw = req.headers.get("X-Dev-Email");
    let email: string;
    try {
      email = normalizeEmail(raw ?? "dev@localhost");
    } catch {
      throw new HttpError(401, "unauthorized");
    }
    return { email, sub: "dev" };
  }

  const domain = env.ACCESS_TEAM_DOMAIN;
  const aud = env.ACCESS_AUD;
  if (!domain || !aud || !DOMAIN_RE.test(domain)) throw new HttpError(503, "access_not_configured");

  const jwt = req.headers.get("Cf-Access-Jwt-Assertion");
  if (!jwt) unauthorized();
  const parts = jwt.split(".");
  if (parts.length !== 3 || parts.some((p) => !/^[A-Za-z0-9_-]+$/.test(p))) unauthorized();
  const [h, p, s] = parts as [string, string, string];
  const header = parsePart(h);
  if (header.alg !== "RS256" || typeof header.kid !== "string") unauthorized();

  let keys = await loadKeys(domain, false);
  let key = keys.get(header.kid);
  if (!key) {
    keys = await loadKeys(domain, true);
    key = keys.get(header.kid);
  }
  if (!key) unauthorized();

  let sig: Uint8Array;
  try {
    sig = b64urlDecode(s); // atob throws on a length of 1 mod 4: a bad token, not a server error
  } catch {
    return unauthorized();
  }
  const ok = await crypto.subtle.verify("RSASSA-PKCS1-v1_5", key, sig, new TextEncoder().encode(`${h}.${p}`));
  if (!ok) unauthorized();

  const claims = parsePart(p);
  const now = Math.floor(Date.now() / 1000);
  if (typeof claims.exp !== "number" || claims.exp <= now) unauthorized("token_expired");
  if (claims.nbf !== undefined && (typeof claims.nbf !== "number" || claims.nbf > now + 30)) unauthorized();
  const auds = Array.isArray(claims.aud) ? claims.aud : [claims.aud];
  if (!auds.includes(aud)) unauthorized();
  if (claims.iss !== `https://${domain}`) unauthorized();
  // The email is the identity key. Tokens without one (service tokens) are refused.
  if (typeof claims.email !== "string") unauthorized("no_email");
  let email: string;
  try {
    email = normalizeEmail(claims.email);
  } catch {
    return unauthorized("no_email");
  }
  return { email, sub: typeof claims.sub === "string" ? claims.sub : null };
}
