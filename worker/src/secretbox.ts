// Secrets the server has to keep and use again (a mail password, hashes of hardware ids), under one Worker secret:
// SETTINGS_KEY, 32 random bytes in base64, set by the owner with `npx wrangler secret put SETTINGS_KEY`.
// HKDF-SHA256(SETTINGS_KEY, purpose) gives one key per purpose. A sealed field is `v1.<key_id>.<iv>.<ciphertext>`,
// bound to its purpose, field name and context (for a password: host, port and username it belongs to).
// Without SETTINGS_KEY everything that does not need it works as before.
import { HttpError, b64url, b64urlDecode } from "./util";

/** "smtp" and "cflist" (the token of the login list): AES-256-GCM. "hwid" and "selfdelete": HMAC-SHA256. */
export type SealPurpose = "smtp" | "cflist";
export type MacPurpose = "hwid" | "selfdelete";

export function hasSettingsKey(env: Env): boolean {
  return (env.SETTINGS_KEY ?? "").trim() !== "";
}

function master(env: Env): Uint8Array {
  if (!hasSettingsKey(env)) throw new HttpError(409, "no_settings_key");
  let raw: Uint8Array | null = null;
  try {
    raw = b64urlDecode(env.SETTINGS_KEY!.trim().replace(/=+$/, ""));
  } catch {
    /* not base64 */
  }
  if (raw?.length !== 32) throw new HttpError(409, "invalid_settings_key");
  return raw;
}

const hex = (b: Uint8Array) => [...b].map((x) => x.toString(16).padStart(2, "0")).join("");
const utf8 = (s: string) => new TextEncoder().encode(s);

/** The key of one purpose and its id: the first 8 hex characters of SHA-256 over the derived key. */
async function derive(env: Env, purpose: SealPurpose | MacPurpose): Promise<{ bytes: ArrayBuffer; id: string }> {
  const base = await crypto.subtle.importKey("raw", master(env), "HKDF", false, ["deriveBits"]);
  const bytes = await crypto.subtle.deriveBits({ name: "HKDF", hash: "SHA-256", salt: new Uint8Array(0), info: utf8(purpose) }, base, 256);
  return { bytes, id: hex(new Uint8Array(await crypto.subtle.digest("SHA-256", bytes))).slice(0, 8) };
}

/** Which SETTINGS_KEY a stored value of this purpose was made with: a different id means the secret was changed. */
export async function keyId(env: Env, purpose: SealPurpose | MacPurpose): Promise<string> {
  return (await derive(env, purpose)).id;
}

const aesKey = (bytes: ArrayBuffer, use: "encrypt" | "decrypt") => crypto.subtle.importKey("raw", bytes, "AES-GCM", false, [use]);
// JSON keeps the parts apart: no two different lists give the same bytes
const aad = (purpose: SealPurpose, field: string, context: (string | number)[]) => utf8(JSON.stringify([purpose, field, ...context.map(String)]));

export async function seal(env: Env, purpose: SealPurpose, field: string, context: (string | number)[], plain: string): Promise<string> {
  const k = await derive(env, purpose);
  const iv = crypto.getRandomValues(new Uint8Array(12));
  const ct = await crypto.subtle.encrypt({ name: "AES-GCM", iv, additionalData: aad(purpose, field, context) }, await aesKey(k.bytes, "encrypt"), utf8(plain));
  return `v1.${k.id}.${b64url(iv)}.${b64url(new Uint8Array(ct))}`;
}

/**
 * The plain text of a sealed field. 409 `no_settings_key` / `invalid_settings_key`: the secret is missing or unusable;
 * 409 `settings_key_changed`: sealed under another secret (it has to be typed again); 409 `invalid_box`: not a sealed
 * field, altered, or sealed for another field or context.
 */
export async function open(env: Env, purpose: SealPurpose, field: string, context: (string | number)[], box: string): Promise<string> {
  const k = await derive(env, purpose);
  const m = /^v1\.([0-9a-f]{8})\.([A-Za-z0-9_-]{16})\.([A-Za-z0-9_-]{22,})$/.exec(box);
  if (!m) throw new HttpError(409, "invalid_box");
  if (m[1] !== k.id) throw new HttpError(409, "settings_key_changed");
  try {
    const plain = await crypto.subtle.decrypt(
      { name: "AES-GCM", iv: b64urlDecode(m[2]!), additionalData: aad(purpose, field, context) },
      await aesKey(k.bytes, "decrypt"),
      b64urlDecode(m[3]!),
    );
    return new TextDecoder().decode(plain);
  } catch {
    throw new HttpError(409, "invalid_box");
  }
}

/** HMAC-SHA256 of `data` in hex, with the id of the key it was made with. */
export async function mac(env: Env, purpose: MacPurpose, data: string): Promise<{ key_id: string; hex: string }> {
  const k = await derive(env, purpose);
  const key = await crypto.subtle.importKey("raw", k.bytes, { name: "HMAC", hash: "SHA-256" }, false, ["sign"]);
  return { key_id: k.id, hex: hex(new Uint8Array(await crypto.subtle.sign("HMAC", key, utf8(data)))) };
}
