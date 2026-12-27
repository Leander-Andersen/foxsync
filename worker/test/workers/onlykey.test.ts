import { describe, expect, it } from "vitest";
import { ADMIN, call, enrollDevice, ensureAccount, ensureKey, freshEmail, jsonOf } from "./helpers";

const onlyKey = async (id: string) => (await jsonOf(await call(`/app/api/admin/devices/${id}`, { as: ADMIN }))).only_key;

describe("the administrator hears of the only computer with a key", () => {
  it("until another computer has shown that it has the key itself", async () => {
    const email = freshEmail("only");
    await ensureAccount(email);
    const a = await enrollDevice("Work", email);
    const key = await ensureKey(a);
    await call("/api/me?held=" + key, { token: a.access });
    const b = await enrollDevice("Shop", email);
    expect(await onlyKey(a.deviceId)).toBe(true);
    // b never said anything: it may hold any key, and nobody else has shown b's
    expect(await onlyKey(b.deviceId)).toBe(false);
    await call("/api/me?held=", { token: b.access });
    expect(await onlyKey(b.deviceId)).toBe(false);
    await call("/api/me?held=" + key, { token: b.access });
    // a copy it says it has is not yet shown by a signature
    const shown = (await jsonOf(await call("/app/api/overview", { as: email }))).devices.find((d: any) => d.id === b.deviceId).proven_key_ids;
    expect(await onlyKey(a.deviceId)).toBe(!shown.includes(key));
    expect((await call(`/app/api/devices/${b.deviceId}`, { method: "DELETE", as: email })).status).toBe(200);
    expect(await onlyKey(a.deviceId)).toBe(true);
    expect(await onlyKey(b.deviceId)).toBe(false);
  });
});
