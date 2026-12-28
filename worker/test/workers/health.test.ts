import { env } from "cloudflare:workers";
import { describe, expect, it } from "vitest";
import { ADMIN, call, enrollDevice, ensureAccount, freshEmail, jsonOf, type Dev } from "./helpers";

const AGENT = "foxsync-agent/0.13.0 (windows; amd64)";
const put = (d: Dev, codes: unknown, ua = AGENT) => call("/api/devices/me/health", { method: "PUT", token: d.access, headers: { "user-agent": ua }, json: { codes } });
const seen = async (d: Dev, ua = AGENT) =>
  (await jsonOf(await call("/api/overview", { token: d.access, headers: { "user-agent": ua } }))).devices.find((x: any) => x.id === d.deviceId);

describe("PUT /api/devices/me/health", () => {
  it("shows what a computer says about itself everywhere computers are listed", async () => {
    const email = freshEmail("health");
    const d = await enrollDevice("Work", email);
    await ensureAccount(email);
    expect((await seen(d)).health).toBeNull(); // never reported: not "all well"
    expect((await put(d, [{ code: "program_missing", since: 5 }])).status).toBe(200);
    const want = [{ code: "program_missing", since: 5 }];
    expect((await seen(d)).health.codes).toEqual(want);
    const mine = await jsonOf(await call("/app/api/devices", { as: email }));
    expect(mine.devices[0].health.codes).toEqual(want);
    const all = await jsonOf(await call("/app/api/admin/devices?q=" + encodeURIComponent(email), { as: ADMIN }));
    expect(all.devices[0].health.codes).toEqual(want);
    expect((await jsonOf(await call("/app/api/admin/devices/" + d.deviceId, { as: ADMIN }))).health.codes).toEqual(want);
    expect((await put(d, [])).status).toBe(200);
    expect((await seen(d)).health.codes).toEqual([]);
  });

  it("forgets a report when another version runs there", async () => {
    const d = await enrollDevice("Shop", freshEmail("health"));
    await put(d, []);
    expect((await seen(d, "foxsync-agent/0.12.0 (windows; amd64)")).health).toBeNull();
  });

  it("keeps listed codes, reasons and times only", async () => {
    const d = await enrollDevice("Alice", freshEmail("health"));
    const r = await put(d, [
      { code: "update_failed", since: 7, why: "blocked", text: "C:\\Users\\alice", path: "x" },
      { code: "a_newer_code", since: 1 },
      { code: "sync_failing", since: 2, why: "C:\\Users\\alice" },
    ]);
    expect(r.status).toBe(200);
    const row = await env.DB.prepare("SELECT health FROM devices WHERE id = ?1").bind(d.deviceId).first<{ health: string }>();
    expect(JSON.parse(row!.health)).toEqual([
      { code: "update_failed", since: 7, why: "blocked" },
      { code: "sync_failing", since: 2 },
    ]);
    for (const bad of [null, "x", [{ code: "paused" }], [{ code: "paused", since: -1 }], Array(41).fill({ code: "paused", since: 1 })]) expect((await put(d, bad)).status).toBe(400);
  });
});
