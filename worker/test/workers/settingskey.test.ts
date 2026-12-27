// GET /app/api/admin/settings-key: what the "Check again" button of the set-up steps asks.
import { env } from "cloudflare:workers";
import { beforeEach, describe, expect, it } from "vitest";
import { ADMIN, baseEnv, call, ensureAccount, freshEmail, jsonOf, type TestEnv } from "./helpers";

const key = (c: string) => btoa(c.repeat(32));
const withKey = (k: string | undefined) => new Proxy(baseEnv(), { get: (t, p) => (p === "SETTINGS_KEY" ? k : Reflect.get(t, p)) }) as TestEnv;
const ask = async (k: string | undefined, as = ADMIN) => jsonOf(await call("/app/api/admin/settings-key", { as }, withKey(k)));

beforeEach(async () => {
  await env.DB.prepare("DELETE FROM mail_settings").run();
});

describe("is SETTINGS_KEY there and usable", () => {
  it("missing, unusable and usable", async () => {
    expect(await ask(undefined)).toEqual({ state: "no_settings_key", password_locked_with_another: false });
    expect(await ask("not 32 bytes")).toEqual({ state: "invalid_settings_key", password_locked_with_another: false });
    // as the page makes it: standard base64 of 32 random bytes
    expect(await ask(btoa(String.fromCharCode(...crypto.getRandomValues(new Uint8Array(32)))))).toEqual({ state: "ok", password_locked_with_another: false });
  });
  it("says when the saved password was locked with another key", async () => {
    const put = await call(
      "/app/api/admin/mail",
      { method: "PUT", as: ADMIN, json: { host: "smtp.example.org", port: 465, username: "a@example.org", password: "made up", from_name: "f", from_address: "a@example.org", per_hour: 10 } },
      withKey(key("a")),
    );
    expect(put.status).toBe(200);
    expect(await ask(key("a"))).toEqual({ state: "ok", password_locked_with_another: false });
    expect(await ask(key("b"))).toEqual({ state: "ok", password_locked_with_another: true });
  });
  it("is for administrators only and never gives the key back", async () => {
    const other = freshEmail("nobody");
    await ensureAccount(other);
    expect((await call("/app/api/admin/settings-key", { as: other }, withKey(key("a")))).status).toBe(403);
    expect(await (await call("/app/api/admin/settings-key", { as: ADMIN }, withKey(key("a")))).text()).not.toContain(key("a"));
  });
});
