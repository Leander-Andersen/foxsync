import { afterEach, describe, expect, it, vi } from "vitest";
import { resetAccessCache } from "../../src/access";
import { b64url } from "../../src/util";
import { call, withVars } from "./helpers";

const TEAM = "team.example.org";
const AUD = "aud-tag-123";

async function setup() {
  const pair = (await crypto.subtle.generateKey(
    { name: "RSASSA-PKCS1-v1_5", modulusLength: 2048, publicExponent: new Uint8Array([1, 0, 1]), hash: "SHA-256" },
    true,
    ["sign", "verify"],
  )) as CryptoKeyPair;
  const jwk = (await crypto.subtle.exportKey("jwk", pair.publicKey)) as JsonWebKey;
  const enc = (o: unknown) => b64url(new TextEncoder().encode(JSON.stringify(o)));
  const sign = async (claims: Record<string, unknown>, kid = "k1") => {
    const h = enc({ alg: "RS256", kid });
    const p = enc(claims);
    const sig = new Uint8Array(await crypto.subtle.sign("RSASSA-PKCS1-v1_5", pair.privateKey, new TextEncoder().encode(`${h}.${p}`)));
    return `${h}.${p}.${b64url(sig)}`;
  };
  const spy = vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
    expect(String(input)).toBe(`https://${TEAM}/cdn-cgi/access/certs`);
    return new Response(JSON.stringify({ keys: [{ kid: "k1", kty: "RSA", n: jwk.n, e: jwk.e }] }), { headers: { "content-type": "application/json" } });
  });
  return { sign, spy };
}

const E = () => withVars({ DEV_BYPASS_ACCESS: "false", ACCESS_TEAM_DOMAIN: TEAM, ACCESS_AUD: AUD });
const now = () => Math.floor(Date.now() / 1000);

afterEach(() => {
  vi.restoreAllMocks();
  resetAccessCache();
});

describe("Cloudflare Access JWT", () => {
  it("accepts a valid RS256 JWT and caches the JWKS", async () => {
    resetAccessCache();
    const { sign, spy } = await setup();
    const jwt = await sign({ aud: [AUD], iss: `https://${TEAM}`, exp: now() + 300, nbf: now() - 5, email: "me@example.org" });
    const r1 = await call("/api/admin/devices", { headers: { "Cf-Access-Jwt-Assertion": jwt } }, E());
    expect(r1.status).toBe(200);
    const r2 = await call("/api/admin/devices", { headers: { "Cf-Access-Jwt-Assertion": jwt } }, E());
    expect(r2.status).toBe(200);
    expect(spy).toHaveBeenCalledTimes(1);
  });

  it("rejects wrong aud, wrong iss, expired, not-yet-valid, bad signature, unknown kid", async () => {
    resetAccessCache();
    const { sign } = await setup();
    const good = { aud: [AUD], iss: `https://${TEAM}`, exp: now() + 300 };
    const cases: Record<string, string> = {
      aud: await sign({ ...good, aud: ["other"] }),
      iss: await sign({ ...good, iss: "https://evil.example" }),
      expired: await sign({ ...good, exp: now() - 10 }),
      nbf: await sign({ ...good, nbf: now() + 3600 }),
      kid: await sign(good, "unknown"),
    };
    const tampered = (await sign(good)).split(".");
    tampered[1] = b64url(new TextEncoder().encode(JSON.stringify({ ...good, aud: [AUD], exp: now() + 99999 })));
    cases.tampered = tampered.join(".");
    for (const [name, jwt] of Object.entries(cases)) {
      const r = await call("/api/admin/devices", { headers: { "Cf-Access-Jwt-Assertion": jwt } }, E());
      expect(r.status, name).toBe(401);
    }
  });

  it("DEV_BYPASS_ACCESS is ignored on non-local hostnames", async () => {
    const e = withVars({ DEV_BYPASS_ACCESS: "true", ACCESS_TEAM_DOMAIN: "", ACCESS_AUD: "" });
    const r = await (await import("../../src/index")).default.fetch(new Request("https://foxsync.isame12.no/api/admin/devices"), e);
    expect(r.status).toBe(503);
    const r2 = await (await import("../../src/index")).default.fetch(new Request("https://example.com/api/admin/devices"), e);
    expect(r2.status).toBe(503);
  });
});
