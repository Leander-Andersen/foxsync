import { env } from "cloudflare:workers";
import { describe, expect, it } from "vitest";
import { USER, call, enrollDevice, ensureAccount, freshEmail, jsonOf, ensureKey } from "./helpers";

const device = async (email: string, id: string) => (await jsonOf(await call("/app/api/overview", { as: email }))).devices.find((d: any) => d.id === id);

describe("a person's computers", () => {
  it("the overview says which keys a computer has shown to hold", async () => {
    const email = freshEmail("keys");
    await ensureAccount(email);
    const a = await enrollDevice("Work", email);
    const key = await ensureKey(a);
    const b = await enrollDevice("Shop", email);
    expect(await device(email, b.deviceId)).toMatchObject({ keys_reported_at: null, proven_key_ids: [] });
    await call("/api/me?held=", { token: b.access });
    expect((await device(email, b.deviceId)).keys_reported_at).toBeGreaterThan(0);
    expect((await device(email, b.deviceId)).proven_key_ids).toEqual([]);
    await call("/api/me?held=" + key, { token: a.access });
    expect((await device(email, a.deviceId)).proven_key_ids).toEqual([key]);
  });

  it("the owner renames a computer on the website and from a computer; others cannot", async () => {
    const email = freshEmail("ren");
    await ensureAccount(email);
    const a = await enrollDevice("Work", email);
    const b = await enrollDevice("Work", email);
    const patch = (path: string, init: Record<string, unknown>) => call(path, { method: "PATCH", ...init });
    expect((await patch(`/app/api/devices/${a.deviceId}`, { as: email, json: { name: "  Laptop " } })).status).toBe(200);
    expect((await device(email, a.deviceId)).name).toBe("Laptop");
    expect((await patch(`/api/devices/${b.deviceId}`, { token: a.access, json: { name: "Shop" } })).status).toBe(200);
    expect((await device(email, b.deviceId)).name).toBe("Shop");
    for (const name of ["", "   ", "x".repeat(65), "a\u0007b", 7, null]) {
      expect((await patch(`/app/api/devices/${a.deviceId}`, { as: email, json: { name } })).status).toBe(400);
    }
    // another account
    const other = freshEmail("other");
    await ensureAccount(other);
    const c = await enrollDevice("Theirs", other);
    expect((await patch(`/app/api/devices/${c.deviceId}`, { as: email, json: { name: "mine" } })).status).toBe(404);
    expect((await patch(`/api/devices/${c.deviceId}`, { token: a.access, json: { name: "mine" } })).status).toBe(404);
    expect((await device(other, c.deviceId)).name).toBe("Theirs");
    // a removed computer
    expect((await call(`/app/api/devices/${b.deviceId}`, { method: "DELETE", as: email })).status).toBe(200);
    expect((await patch(`/app/api/devices/${b.deviceId}`, { as: email, json: { name: "back" } })).status).toBe(404);
    const lines = await env.DB.prepare("SELECT actor_email, target FROM audit_log WHERE action = 'device.rename' AND target IN (?1, ?2) ORDER BY id").bind(a.deviceId, b.deviceId).all();
    expect(lines.results).toEqual([
      { actor_email: email, target: a.deviceId },
      { actor_email: "device:" + a.deviceId, target: b.deviceId },
    ]);
  });

  it("a denied sign-up says from when it can be asked again", async () => {
    const email = freshEmail("denied");
    await call("/app/api/signup", { method: "POST", as: email, json: {} });
    expect((await jsonOf(await call("/app/api/session", { as: email }))).signup_retry_at).toBeUndefined();
    const at = Date.now() - 3600_000;
    await env.DB.prepare("UPDATE signup_requests SET status = 'denied', decided_at = ?2 WHERE email = ?1").bind(email, at).run();
    expect((await jsonOf(await call("/app/api/session", { as: email }))).signup_retry_at).toBe(at + 24 * 3600_000);
  });
});
