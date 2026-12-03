import { describe, expect, it } from "vitest";
import { call, enrollDevice, ensureAccount, freshEmail, jsonOf, newProfile, putBlob } from "./helpers";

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
    expect(ov.account.sync_settings).toEqual({ push_every_min: null, poll_every_min: null, paused: false });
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
});
