import { describe, expect, it } from "vitest";
import { hasSettingsKey, keyId, mac, open, seal, type SealPurpose } from "../../src/secretbox";
import { baseEnv } from "./helpers";

// made-up values: 32 bytes each
const KEY = btoa("a".repeat(32));
const OTHER = btoa("b".repeat(32));
const withKey = (k?: string) => ({ ...baseEnv(), SETTINGS_KEY: k }) as unknown as Env;
const ctx = ["smtp.example.org", 587, "alice@example.org"];
const code = (c: string) => expect.objectContaining({ status: 409, code: c });

describe("secretbox", () => {
  it("opens what it sealed, and seals differently each time", async () => {
    const env = withKey(KEY);
    const a = await seal(env, "smtp", "password", ctx, "pässword ø");
    expect(a).toMatch(/^v1\.[0-9a-f]{8}\.[A-Za-z0-9_-]{16}\.[A-Za-z0-9_-]+$/);
    expect(a.split(".")[1]).toBe(await keyId(env, "smtp"));
    expect(await seal(env, "smtp", "password", ctx, "pässword ø")).not.toBe(a);
    expect(await open(env, "smtp", "password", ctx, a)).toBe("pässword ø");
    expect(await open(env, "smtp", "password", ctx, await seal(env, "smtp", "password", ctx, ""))).toBe("");
  });

  it("refuses another purpose, field, context, or an altered box", async () => {
    const env = withKey(KEY);
    const box = await seal(env, "smtp", "password", ctx, "secret");
    await expect(open(env, "hwid" as SealPurpose, "password", ctx, box)).rejects.toThrow(code("settings_key_changed"));
    await expect(open(env, "smtp", "other", ctx, box)).rejects.toThrow(code("invalid_box"));
    await expect(open(env, "smtp", "password", ["smtp.example.org", 465, "alice@example.org"], box)).rejects.toThrow(code("invalid_box"));
    const parts = box.split(".");
    parts[3] = (parts[3]!.startsWith("A") ? "B" : "A") + parts[3]!.slice(1);
    await expect(open(env, "smtp", "password", ctx, parts.join("."))).rejects.toThrow(code("invalid_box"));
    await expect(open(env, "smtp", "password", ctx, "secret")).rejects.toThrow(code("invalid_box"));
  });

  it("says when the secret was changed", async () => {
    const box = await seal(withKey(KEY), "smtp", "password", ctx, "secret");
    await expect(open(withKey(OTHER), "smtp", "password", ctx, box)).rejects.toThrow(code("settings_key_changed"));
  });

  it("says when the secret is missing or unusable", async () => {
    expect(hasSettingsKey(withKey(undefined))).toBe(false);
    expect(hasSettingsKey(withKey(""))).toBe(false);
    expect(hasSettingsKey(withKey(KEY))).toBe(true);
    await expect(seal(withKey(undefined), "smtp", "password", ctx, "x")).rejects.toThrow(code("no_settings_key"));
    await expect(mac(withKey(""), "hwid", "x")).rejects.toThrow(code("no_settings_key"));
    for (const k of ["short", btoa("a".repeat(31)), "!!!not base64!!!"]) await expect(keyId(withKey(k), "smtp")).rejects.toThrow(code("invalid_settings_key"));
  });

  it("macs the same data the same way, under another key than the passwords", async () => {
    const env = withKey(KEY);
    const a = await mac(env, "hwid", "disk:serial");
    expect(a.hex).toMatch(/^[0-9a-f]{64}$/);
    expect(await mac(env, "hwid", "disk:serial")).toEqual(a);
    expect((await mac(env, "hwid", "disk:other")).hex).not.toBe(a.hex);
    expect((await mac(withKey(OTHER), "hwid", "disk:serial")).hex).not.toBe(a.hex);
    expect(a.key_id).not.toBe(await keyId(env, "smtp"));
  });
});
