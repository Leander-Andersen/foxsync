import { describe, expect, it } from "vitest";
import { ADMIN, call, enrollDevice, ensureAccount, freshEmail, jsonOf, newProfile, putBlob } from "./helpers";

describe("sync request, sync settings and last-synced", () => {
  it("the web app asks the computers to sync; devices read it; rate limited", async () => {
    const email = freshEmail("sr");
    const d = await enrollDevice("pc", email);
    const before = await jsonOf(await call("/api/sync-config", { token: d.access }));
    expect(before.sync_requested_at).toBeNull();
    expect(before.settings).toMatchObject({ push_every_min: null, poll_every_min: null, paused: false });
    const r = await call("/app/api/sync-request", { method: "POST", as: email, json: {} });
    expect(r.status).toBe(201);
    const at = (await jsonOf(r)).sync_requested_at;
    expect((await jsonOf(await call("/api/sync-config", { token: d.access }))).sync_requested_at).toBe(at);
    const again = await call("/app/api/sync-request", { method: "POST", as: email, json: {} });
    expect(again.status).toBe(429);
    expect((await jsonOf(again)).error).toBe("sync_request_too_soon");
    // CSRF: cross-site is refused like every /app/api mutation
    const x = await call("/app/api/sync-request", { method: "POST", as: email, json: {}, headers: { origin: "https://evil.example" } });
    expect(x.status).toBe(403);
    // another account never sees it
    const other = await enrollDevice("pc2", freshEmail("sr"));
    expect((await jsonOf(await call("/api/sync-config", { token: other.access }))).sync_requested_at).toBeNull();
    // device auth required
    expect((await call("/api/sync-config")).status).toBe(401);
    // a device cannot use the browser route
    expect((await call("/app/api/sync-request", { method: "POST", token: d.access, json: {} })).status).toBeGreaterThanOrEqual(401);
  });

  it("a computer asks the others of its own account to sync (foxsync sync --all-computers)", async () => {
    const email = freshEmail("srd");
    const a = await enrollDevice("pc-a", email);
    const b = await enrollDevice("pc-b", email);
    const other = await enrollDevice("pc-c", freshEmail("srd"));
    expect((await call("/api/sync-request", { method: "POST", json: {} })).status).toBe(401);
    const r = await call("/api/sync-request", { method: "POST", token: a.access, json: {} });
    expect(r.status).toBe(201);
    const at = (await jsonOf(r)).sync_requested_at;
    expect((await jsonOf(await call("/api/sync-config", { token: b.access }))).sync_requested_at).toBe(at);
    expect((await jsonOf(await call("/api/sync-config", { token: other.access }))).sync_requested_at).toBeNull();
    expect((await call("/api/sync-request", { method: "POST", token: b.access, json: {} })).status).toBe(429);
  });

  it("devices report their last sync; the overview shows it with the committing device", async () => {
    const email = freshEmail("ls");
    const d = await enrollDevice("main-pc", email);
    const pid = await newProfile(d, "P");
    const manifest = await putBlob(d);
    const c = await call(`/api/profiles/${pid}/layers/common/commits`, { method: "POST", token: d.access, json: { base: null, manifest_blob: manifest, size: 5, blobs: [] } });
    expect(c.status).toBe(201);
    const now = Date.now();
    expect((await call("/api/devices/me/synced", { method: "POST", token: d.access, json: { at: now } })).status).toBe(200);
    expect((await call("/api/devices/me/synced", { method: "POST", token: d.access, json: { at: now + 3_600_000 } })).status).toBe(400);
    expect((await call("/api/devices/me/synced", { method: "POST", token: d.access, json: { at: "x" } })).status).toBe(400);
    const ov = await jsonOf(await call("/app/api/overview", { as: email }));
    expect(ov.devices.find((x: any) => x.id === d.deviceId).last_sync_at).toBe(now);
    const p = ov.profiles.find((x: any) => x.id === pid);
    expect(p.layers.common.last_commit_device).toBe("main-pc");
    expect(p.layers.common.last_commit_device_id).toBe(d.deviceId);
    expect(p.layers.firefox.last_commit_device).toBeNull();
    expect(ov.account.sync_requested_at).toBeNull();
    expect(ov.account.sync_settings).toEqual({ push_every_min: null, poll_every_min: null, paused: false, auto_update: null });
  });

  it("a computer removes itself from the account: its login ends at once, the others stay", async () => {
    const email = freshEmail("lv");
    const [d, other] = [await enrollDevice("pc", email), await enrollDevice("laptop", email)];
    expect((await call("/api/devices/me", { method: "DELETE" })).status).toBe(401);
    expect((await call("/api/devices/me", { method: "DELETE", token: d.access })).status).toBe(200);
    expect((await call("/api/me", { token: d.access })).status).toBe(401);
    expect((await call("/api/me", { token: other.access })).status).toBe(200);
    const ov = await jsonOf(await call("/app/api/overview", { as: email }));
    expect(ov.devices.find((x: any) => x.id === d.deviceId)?.revoked_at ?? 1).toBeGreaterThan(0);
    expect(ov.devices.find((x: any) => x.id === other.deviceId).revoked_at).toBeNull();
  });

  it("account sync settings: bounds, partial updates, null resets, device and browser agree", async () => {
    const email = freshEmail("st");
    const d = await enrollDevice("pc", email);
    const put = (json: unknown) => call("/app/api/settings", { method: "PUT", as: email, json: json as any });
    expect((await put({ push_every_min: 0 })).status).toBe(400);
    expect((await put({ push_every_min: 241 })).status).toBe(400);
    expect((await put({ poll_every_min: 61 })).status).toBe(400);
    expect((await put({ poll_every_min: 1.5 })).status).toBe(400);
    expect((await put({ paused: "yes" })).status).toBe(400);
    const ok = await put({ push_every_min: 5, poll_every_min: 2 });
    expect(ok.status).toBe(200);
    expect(await jsonOf(ok)).toMatchObject({ push_every_min: 5, poll_every_min: 2, paused: false });
    const p2 = await put({ paused: true }); // keeps the other two
    expect(await jsonOf(p2)).toMatchObject({ push_every_min: 5, poll_every_min: 2, paused: true });
    const viaDevice = await jsonOf(await call("/api/sync-config", { token: d.access }));
    expect(viaDevice.settings).toMatchObject({ push_every_min: 5, poll_every_min: 2, paused: true });
    // the device can change them too (local GUI / foxsync settings --set)
    const dp = await call("/api/settings", { method: "PUT", token: d.access, json: { paused: false, push_every_min: null } });
    expect(await jsonOf(dp)).toMatchObject({ push_every_min: null, poll_every_min: 2, paused: false });
    expect((await call("/api/settings", { method: "PUT", token: d.access, json: { poll_every_min: 99 } })).status).toBe(400);
    expect((await call("/app/api/settings", { method: "PUT", as: email, json: { paused: true }, headers: { origin: "https://evil.example" } })).status).toBe(403);
    // accounts are isolated
    const other = freshEmail("st");
    await ensureAccount(other);
    expect((await jsonOf(await call("/app/api/settings", { as: other }))).paused).toBe(false);
  });

  it("auto_update: default null (= on), round trip, validation, null resets, device and browser agree, account scoping", async () => {
    const email = freshEmail("au");
    const d = await enrollDevice("pc", email);
    const put = (json: unknown) => call("/app/api/settings", { method: "PUT", as: email, json: json as any });
    const cfg = async () => (await jsonOf(await call("/api/sync-config", { token: d.access }))).settings;
    expect((await cfg()).auto_update).toBeNull();
    expect((await cfg()).defaults.auto_update).toBe(true);
    // validation: only a boolean or null; nothing else is stored
    for (const v of ["yes", 1, 0, "off", {}, []]) expect((await put({ auto_update: v })).status).toBe(400);
    expect((await jsonOf(await put({ auto_update: 1 }))).error).toBe("invalid_auto_update");
    expect((await cfg()).auto_update).toBeNull();
    // off, and the other settings are kept
    expect(await jsonOf(await put({ push_every_min: 5 }))).toMatchObject({ push_every_min: 5, auto_update: null });
    expect(await jsonOf(await put({ auto_update: false }))).toMatchObject({ push_every_min: 5, auto_update: false });
    expect((await cfg()).auto_update).toBe(false);
    // a partial update that does not mention it keeps it
    expect(await jsonOf(await put({ paused: true }))).toMatchObject({ paused: true, auto_update: false });
    // explicit on is distinct from "not set"
    expect(await jsonOf(await put({ auto_update: true }))).toMatchObject({ auto_update: true });
    // the device can change it too (local GUI / foxsync settings --auto-update)
    expect(await jsonOf(await call("/api/settings", { method: "PUT", token: d.access, json: { auto_update: false } }))).toMatchObject({ auto_update: false });
    expect((await call("/api/settings", { method: "PUT", token: d.access, json: { auto_update: "x" } })).status).toBe(400);
    const ov = await jsonOf(await call("/app/api/overview", { as: email }));
    expect(ov.account.sync_settings.auto_update).toBe(false);
    // null resets to the default
    expect(await jsonOf(await put({ auto_update: null }))).toMatchObject({ auto_update: null });
    expect((await cfg()).auto_update).toBeNull();
    // CSRF like every /app/api mutation
    expect((await call("/app/api/settings", { method: "PUT", as: email, json: { auto_update: false }, headers: { origin: "https://evil.example" } })).status).toBe(403);
    expect((await cfg()).auto_update).toBeNull();
    // accounts are isolated
    await put({ auto_update: false });
    const other = freshEmail("au");
    await ensureAccount(other);
    expect((await jsonOf(await call("/app/api/settings", { as: other }))).auto_update).toBeNull();
    const od = await enrollDevice("pc2", freshEmail("au"));
    expect((await jsonOf(await call("/api/sync-config", { token: od.access }))).settings.auto_update).toBeNull();
    // the audit log records the change without anything secret
    const audit = await jsonOf(await call("/app/api/admin/audit?limit=200", { as: ADMIN }));
    expect(JSON.stringify(audit)).toContain("auto_update");
  });
});
