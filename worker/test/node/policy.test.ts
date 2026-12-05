import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import Ajv from "ajv";
import { describe, expect, it } from "vitest";

const root = resolve(import.meta.dirname, "../../../policy");
const read = (f: string) => JSON.parse(readFileSync(resolve(root, f), "utf8"));

describe("policy/default.json", () => {
  const ajv = new Ajv({ allErrors: true });
  const validate = ajv.compile(read("schema.json"));
  const policy = read("default.json");

  it("validates against schema.json", () => {
    const ok = validate(policy);
    expect(validate.errors).toBeNull();
    expect(ok).toBe(true);
  });

  it("auto_update is an optional boolean the owner can set to false to stop agent self-update rollouts", () => {
    expect(policy.auto_update).toBe(true);
    expect(validate({ ...policy, auto_update: false })).toBe(true);
    expect(validate({ ...policy, auto_update: "no" })).toBe(false);
    const { auto_update: _omit, ...without } = policy;
    expect(validate(without)).toBe(true);
  });

  it("rejects malformed rules", () => {
    expect(validate({ ...policy, rules: [{ match: "bogus", target: "common" }] })).toBe(false);
    expect(validate({ ...policy, rules: [{ match: "file:x", target: "nope" }] })).toBe(false);
  });

  it("excludes credentials and session data", () => {
    const excluded = new Set(
      policy.rules.filter((r: { target: string }) => r.target === "exclude").map((r: { match: string }) => r.match),
    );
    for (const f of [
      "logins.json", "key4.db*", "cert9.db*", "cookies.sqlite*", "sessionstore*", "sessionstore-backups/**",
      "formhistory.sqlite*", "autofill-profiles.json", "signedInUser.json", "storage/**", "times.json", "compatibility.ini",
    ]) {
      expect(excluded.has(`file:${f}`), f).toBe(true);
    }
  });

  it("has an extidb rule for uBlock Origin's cache database that excludes", () => {
    const r = policy.rules.find((x: { match: string }) => x.match === "extidb:uBlock0@raymondhill.net/uBlock0CacheStorage");
    expect(r?.target).toBe("exclude");
    expect(validate({ ...policy, rules: [{ match: "extidb:a@b/Db", target: "exclude" }] })).toBe(true);
  });

  it("keeps the moz-extension storage exception before the storage/** exclusion", () => {
    const m: string[] = policy.rules.map((r: { match: string }) => r.match);
    expect(m.indexOf("file:storage/default/moz-extension+++*/**")).toBeLessThan(m.indexOf("file:storage/**"));
  });
});
