import { env } from "cloudflare:workers";
import { setReleasePubkeyForTests } from "../../src/agent";
import worker from "../../src/index";
import { ulid } from "../../src/util";

export const ORIGIN = "http://localhost";
export const PUBKEY = "age1" + "q".repeat(58);
/** Bootstrap admin (vitest.config.ts BOOTSTRAP_ADMINS). */
export const ADMIN = "boot@example.org";
/** The account most single-account tests run in. */
export const USER = "user0@example.org";
export const WRAPPED = "age-encryption.org/v1\n-> X25519 abc\n";

export type TestEnv = Cloudflare.Env;
export function baseEnv(): TestEnv {
  return env as unknown as TestEnv;
}
/** Env with some vars overridden (bindings kept). */
export function withVars(
  vars: Partial<Record<"ACCESS_TEAM_DOMAIN" | "ACCESS_AUD" | "DEV_BYPASS_ACCESS" | "DEV_BYPASS_LOCAL_ONLY" | "BOOTSTRAP_ADMINS", string>>,
): TestEnv {
  const e = baseEnv();
  return new Proxy(e, {
    get: (t, k) => (k in vars ? (vars as Record<string | symbol, unknown>)[k] : Reflect.get(t, k)),
  });
}

type CallInit = RequestInit & { json?: unknown; token?: string; headers?: Record<string, string>; as?: string };

/**
 * Browser calls (/app/api) act as `as` (dev bypass X-Dev-Email, default dev@localhost) and, for mutations,
 * carry a same-origin Origin and a JSON content type like the real GUI does.
 */
export function call(path: string, init: CallInit = {}, e: TestEnv = baseEnv()): Promise<Response> {
  const headers: Record<string, string> = { ...(init.headers ?? {}) };
  let body = init.body;
  if (init.json !== undefined) {
    headers["content-type"] = "application/json";
    body = JSON.stringify(init.json);
  }
  if (init.token) headers.authorization = `Bearer ${init.token}`;
  if (init.as) headers["x-dev-email"] = init.as;
  const method = (init.method ?? "GET").toUpperCase();
  if (path.startsWith("/app/api/") && method !== "GET" && method !== "HEAD") {
    headers.origin ??= ORIGIN;
    headers["content-type"] ??= "application/json";
  }
  const { json: _j, token: _t, headers: _h, as: _a, ...rest } = init;
  return worker.fetch(new Request(ORIGIN + path, { ...rest, headers, body }), e);
}

export async function jsonOf<T = any>(r: Response): Promise<T> {
  return (await r.json()) as T;
}

let nUser = 0;
export const freshEmail = (prefix = "u") => `${prefix}${++nUser}-${Date.now().toString(36)}@example.org`;

/** Make sure `email` has an account (sign up, admin approves). Returns the account id. */
export async function ensureAccount(email: string, name = email): Promise<string> {
  const s = await jsonOf(await call("/app/api/session", { as: email }));
  if (s.account) return s.account.id;
  const r = await call("/app/api/signup", { method: "POST", as: email });
  if (r.status !== 201 && r.status !== 200) throw new Error("signup failed " + r.status);
  const ap = await call(`/app/api/admin/signups/${encodeURIComponent(email)}/approve`, { method: "POST", as: ADMIN, json: { name } });
  if (ap.status !== 201) throw new Error("approve signup failed " + ap.status);
  return (await jsonOf(ap)).account_id;
}

export interface Dev {
  deviceId: string;
  access: string;
  refresh: string;
  email: string;
}

let n = 0;
/** Enroll a device into the account of `email` (typed user code, approved by that user). */
export async function enrollDevice(name = `dev-${++n}`, email = USER): Promise<Dev> {
  await ensureAccount(email);
  const start = await jsonOf(await call("/api/enroll/start", { method: "POST", json: { name, pubkey: PUBKEY } }));
  const ap = await call("/app/api/enrollments/approve", { method: "POST", as: email, json: { user_code: start.user_code } });
  if (ap.status !== 200) throw new Error("approve failed " + ap.status);
  const polled = await jsonOf(await call("/api/enroll/poll", { method: "POST", json: { device_code: start.device_code } }));
  const tok = await jsonOf(await call("/api/token", { method: "POST", json: { refresh_token: polled.refresh_token } }));
  return { deviceId: polled.device_id, access: tok.access_token, refresh: tok.refresh_token, email };
}

/** Give the device's account its first key (once) and return the key id. */
export async function ensureKey(dev: Dev): Promise<string> {
  const me = await jsonOf(await call("/api/me", { token: dev.access }));
  if (me.account.has_key) return me.account.primary_key_id;
  const key_id = ulid();
  const r = await call("/api/keys", { method: "POST", token: dev.access, json: { key_id, wrapped: WRAPPED } });
  if (r.status !== 201) throw new Error("key create failed " + r.status);
  return key_id;
}

export function randHex(bytes = 32): string {
  return [...crypto.getRandomValues(new Uint8Array(bytes))].map((b) => b.toString(16).padStart(2, "0")).join("");
}

export async function putBlob(dev: Dev, data = crypto.getRandomValues(new Uint8Array(64)), id = randHex()): Promise<string> {
  const r = await call(`/api/blobs/${id}`, { method: "PUT", token: dev.access, body: data });
  if (r.status !== 200 && r.status !== 201) throw new Error("blob put failed " + r.status);
  return id;
}

export async function newProfile(dev: Dev, name = "p"): Promise<string> {
  await ensureKey(dev);
  const r = await call("/api/profiles", { method: "POST", token: dev.access, json: { name } });
  if (r.status !== 201) throw new Error("profile create failed " + r.status);
  return (await jsonOf(r)).id;
}

/** Generate a throwaway ed25519 key, trust it in the Worker and publish `manifest` signed with it (returns the key pair). */
export async function signedRelease(manifest: string) {
  const pair = (await crypto.subtle.generateKey({ name: "Ed25519" }, true, ["sign", "verify"])) as CryptoKeyPair;
  const spki = new Uint8Array((await crypto.subtle.exportKey("spki", pair.publicKey)) as ArrayBuffer);
  let b64 = "";
  for (const b of spki) b64 += String.fromCharCode(b);
  setReleasePubkeyForTests(`-----BEGIN PUBLIC KEY-----\n${btoa(b64)}\n-----END PUBLIC KEY-----`);
  const sigBytes = new Uint8Array(await crypto.subtle.sign({ name: "Ed25519" }, pair.privateKey, new TextEncoder().encode(manifest)));
  let sb = "";
  for (const b of sigBytes) sb += String.fromCharCode(b);
  await env.BLOBS.put("agent/manifest.json", manifest);
  await env.BLOBS.put("agent/manifest.json.sig", btoa(sb) + "\n");
  return pair;
}

