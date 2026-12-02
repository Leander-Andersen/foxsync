// TEMPORARY developer diagnostics — remove with src/diag.ts.
import { env } from "cloudflare:workers";
import { describe, expect, it } from "vitest";
import { call, enrollDevice, withVars } from "./helpers";

const ev = (over: Record<string, unknown> = {}) => ({ t: 1, kind: "timing", event: "push", duration_ms: 12, data: { files: 3 }, ...over });
const batch = (events: unknown[]) => ({ agent_version: "0.3.3", os: "linux", arch: "amd64", events });
const on = () => withVars({ DIAG_ENABLED: "true" } as never);

describe("POST /api/diag", () => {
  it("stores a batch for an authenticated device", async () => {
    const d = await enrollDevice();
    const r = await call("/api/diag", { method: "POST", token: d.access, json: batch([ev(), ev({ kind: "warn", event: "deferred_locked", file: "places.sqlite", duration_ms: undefined })]) }, on());
    expect(r.status).toBe(200);
    const rows = await env.DB.prepare("SELECT kind, event, file, device_id FROM diag_events WHERE device_id = ?1 ORDER BY id").bind(d.deviceId).all();
    expect(rows.results.map((x) => x.event)).toEqual(["push", "deferred_locked"]);
    expect(rows.results[1]!.file).toBe("places.sqlite");
  });

  it("rejects unauthenticated, bad kinds, too many events, oversized bodies; drops absolute file names", async () => {
    const d = await enrollDevice();
    expect((await call("/api/diag", { method: "POST", json: batch([ev()]) }, on())).status).toBe(401);
    const post = (b: unknown) => call("/api/diag", { method: "POST", token: d.access, json: b }, on());
    expect((await post(batch([ev({ kind: "secret" })]))).status).toBe(400);
    expect((await post(batch(Array.from({ length: 51 }, () => ev())))).status).toBe(413);
    expect((await post(batch([ev({ data: { x: "y".repeat(2000) } })]))).status).toBe(400);
    const big = await call("/api/diag", { method: "POST", token: d.access, body: "x".repeat(70_000), headers: { "content-type": "application/json" } }, on());
    expect(big.status).toBe(413);
    expect((await post(batch([ev({ file: "/home/bob/prefs.js", event: "abs_file_test" })]))).status).toBe(200);
    const row = await env.DB.prepare("SELECT file FROM diag_events WHERE event = 'abs_file_test'").first<{ file: string | null }>();
    expect(row!.file).toBeNull();
  });

  it("is 404 (even without auth) when DIAG_ENABLED is not true", async () => {
    const off = withVars({ DIAG_ENABLED: "false" } as never);
    expect((await call("/api/diag", { method: "POST", json: batch([ev()]) }, off)).status).toBe(404);
    const d = await enrollDevice();
    expect((await call("/api/diag", { method: "POST", token: d.access, json: batch([ev()]) }, off)).status).toBe(404);
  });

  it("rate limits batches per device", async () => {
    const d = await enrollDevice();
    const now = Date.now();
    const stmts = Array.from({ length: 120 }, (_, i) =>
      env.DB.prepare("INSERT INTO diag_events (received_at, batch_id, device_id, account_id, agent_version, os, arch, kind, event) VALUES (?1, ?2, ?3, 'a', '0.3.3', 'linux', 'amd64', 'info', 'x')").bind(now, "b" + i, d.deviceId),
    );
    await env.DB.batch(stmts);
    const r = await call("/api/diag", { method: "POST", token: d.access, json: batch([ev()]) }, on());
    expect(r.status).toBe(429);
  });

  it("the cron prunes rows older than 14 days", async () => {
    const { default: worker } = await import("../../src/index");
    const { createExecutionContext, createScheduledController, waitOnExecutionContext } = await import("cloudflare:test");
    const old = Date.now() - 15 * 86_400_000;
    await env.DB.prepare("INSERT INTO diag_events (received_at, batch_id, device_id, account_id, agent_version, os, arch, kind, event) VALUES (?1, 'o', 'old-dev', 'a', '0.3.3', 'linux', 'amd64', 'info', 'old')").bind(old).run();
    const ctx = createExecutionContext();
    await worker.scheduled(createScheduledController(), env as never, ctx);
    await waitOnExecutionContext(ctx);
    expect(await env.DB.prepare("SELECT 1 AS x FROM diag_events WHERE device_id = 'old-dev'").first()).toBeNull();
  });
});
