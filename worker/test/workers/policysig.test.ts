import { describe, expect, it } from "vitest";
import policy from "../../../policy/default.json";
import { baseEnv, call } from "./helpers";

const SIG = "A".repeat(86) + "==";

describe("GET /policy", () => {
  it("serves exactly JSON.stringify(policy/default.json), the bytes the signature covers", async () => {
    const r = await call("/policy");
    expect(r.status).toBe(200);
    expect(await r.text()).toBe(JSON.stringify(policy));
  });

  it("carries no signature header while policy/default.json.sig is empty (unsigned checkout)", async () => {
    expect((await call("/policy")).headers.get("x-foxsync-policy-sig")).toBeNull();
  });

  it("carries the signature from POLICY_SIG; a malformed one is not sent", async () => {
    const withSig = (v: string) => new Proxy(baseEnv(), { get: (t, k) => (k === "POLICY_SIG" ? v : Reflect.get(t, k)) });
    expect((await call("/policy", {}, withSig(SIG))).headers.get("x-foxsync-policy-sig")).toBe(SIG);
    expect((await call("/policy", {}, withSig("nope\n<script>"))).headers.get("x-foxsync-policy-sig")).toBeNull();
  });
});
