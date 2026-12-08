import { createPublicKey, verify } from "node:crypto";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { describe, expect, it } from "vitest";

const root = resolve(import.meta.dirname, "../../..");

describe("policy/default.json.sig", () => {
  it("is empty or a valid release-key signature over the bytes the Worker serves (JSON.stringify of the policy)", () => {
    const sig = readFileSync(resolve(root, "policy/default.json.sig"), "utf8").trim();
    if (sig === "") return; // not signed yet: agent/scripts/release.sh writes it
    const pem = readFileSync(resolve(root, "agent/internal/release/pubkey.pem"), "utf8");
    const key = createPublicKey(pem.slice(pem.indexOf("-----BEGIN PUBLIC KEY-----")));
    const body = JSON.stringify(JSON.parse(readFileSync(resolve(root, "policy/default.json"), "utf8")));
    expect(verify(null, Buffer.from(body), key, Buffer.from(sig, "base64"))).toBe(true);
  });
});
