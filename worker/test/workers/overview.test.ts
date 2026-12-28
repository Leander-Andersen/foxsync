import { env } from "cloudflare:workers";
import { describe, expect, it } from "vitest";
import worker from "../../src/index";
import { ORIGIN, USER, baseEnv, call, enrollDevice, jsonOf, newProfile, putBlob, type Dev } from "./helpers";

async function commit(d: Dev, pid: string, layer: string, base: string | null, extra: Record<string, unknown> = {}) {
  const manifest = await putBlob(d);
  const res = await call(`/api/profiles/${pid}/layers/${layer}/commits`, {
    method: "POST",
    token: d.access,
    json: { base, manifest_blob: manifest, size: 100, blobs: [], ...extra },
  });
  return { res, id: (await jsonOf(res.clone())).id as string };
}

const variant = (pid: string, over: Record<string, unknown> = {}) => ({
  profile_id: pid,
  family: "firefox",
  local_name: "default-release",
  last_push_at: Date.now() - 1000,
  last_apply_at: null,
  pending_remote: false,
  in_use: false,
  guard: null,
  conflicts: 0,
  ...over,
});

describe("device variants and overview", () => {
  it("devices report variants; admin overview lists profiles, layers and devices", async () => {
    const a = await enrollDevice("laptop");
    const b = await enrollDevice("desktop");
    const pid = await newProfile(a, "Main");
    const c1 = await commit(a, pid, "common", null);
    const c2 = await commit(a, pid, "common", c1.id);
    await commit(a, pid, "firefox", null);

    const put = await call("/api/devices/me/variants", {
      method: "PUT",
      token: a.access,
      json: [
        variant(pid, { in_use: true, conflicts: 2 }),
        variant(pid, { family: "waterfox", local_name: "wf", guard: { flagged: true, opened_by: "firefox", restored: false } }),
      ],
    });
    expect(put.status).toBe(200);
    await call("/api/devices/me/variants", { method: "PUT", token: b.access, json: [variant(pid, { pending_remote: true })] });

    const ov = await jsonOf(await call("/app/api/overview", { as: USER }));
    const p = ov.profiles.find((x: any) => x.id === pid);
    expect(p.name).toBe("Main");
    expect(p.layers.common.head).toBe(c2.id);
    expect(p.layers.common.commits).toBe(2);
    expect(p.layers.common.size).toBe(100);
    expect(p.layers.common.last_commit_at).toBeGreaterThan(0);
    expect(p.layers.waterfox.head).toBeNull();
    const da = ov.devices.find((x: any) => x.id === a.deviceId);
    expect(da.name).toBe("laptop");
    expect(da.has_wrapped_key).toBe(true); // a made the account key
    expect(da.key_ids).toHaveLength(1);
    expect(ov.devices.find((x: any) => x.id === b.deviceId).key_ids).toEqual([]);
    expect(da.variants).toHaveLength(2);
    expect(da.variants.find((v: any) => v.family === "waterfox").guard).toEqual({ flagged: true, opened_by: "firefox", restored: false });
    expect(da.variants.find((v: any) => v.family === "firefox")).toMatchObject({ in_use: true, conflicts: 2, pending_remote: false });
    expect(ov.devices.find((x: any) => x.id === b.deviceId).variants[0].pending_remote).toBe(true);
    expect(ov.enrollments).toBeUndefined(); // codes are typed, never listed to users

    // a new report replaces the previous one
    await call("/api/devices/me/variants", { method: "PUT", token: a.access, json: [] });
    const ov2 = await jsonOf(await call("/app/api/overview", { as: USER }));
    expect(ov2.devices.find((x: any) => x.id === a.deviceId).variants).toEqual([]);

    // device overview: same metadata, no deleted profiles, no enrollments
    await call(`/app/api/profiles/${pid}`, { method: "PATCH", as: USER, json: { deleted: true } });
    const dov = await jsonOf(await call("/api/overview", { token: a.access }));
    expect(dov.profiles.find((x: any) => x.id === pid)).toBeUndefined();
    expect(dov.enrollments).toBeUndefined();
    const aov = await jsonOf(await call("/app/api/overview", { as: USER }));
    expect(aov.profiles.find((x: any) => x.id === pid).deleted_at).toBeGreaterThan(0);
  });

  it("validates and caps reported variants; admin cannot use the device route", async () => {
    const a = await enrollDevice();
    const pid = await newProfile(a);
    const put = (json: unknown) => call("/api/devices/me/variants", { method: "PUT", token: a.access, json: json as any });
    expect((await put({ not: "a list" })).status).toBe(400);
    expect((await put([variant("bad-id")])).status).toBe(400);
    expect((await put([variant(pid, { family: "netscape" })])).status).toBe(400);
    expect((await put([variant(pid, { local_name: "" })])).status).toBe(400);
    expect((await put([variant(pid, { conflicts: -1 })])).status).toBe(400);
    expect((await put([variant(pid, { last_push_at: "yesterday" })])).status).toBe(400);
    expect((await put([variant(pid, { guard: { flagged: "yes" } })])).status).toBe(400);
    expect((await put([variant(pid), variant(pid)])).status).toBe(400); // duplicate
    const many = Array.from({ length: 201 }, (_, i) => variant(pid, { local_name: `p${i}` }));
    expect((await put(many)).status).toBe(400);
    expect((await put(many.slice(0, 200))).status).toBe(200);
    expect((await call("/api/devices/me/variants", { method: "PUT", json: [] })).status).toBe(401);
    expect((await call("/api/devices/me/variants", { method: "PUT", token: a.access, body: "[]", headers: { "content-type": "text/plain" } })).status).toBe(415);
  });

  it("tracks last_seen on authenticated requests, written at most once a minute", async () => {
    const a = await enrollDevice();
    await env.DB.prepare("UPDATE devices SET last_seen_at = NULL WHERE id = ?1").bind(a.deviceId).run();
    await call("/api/me", { token: a.access });
    const t1 = (await env.DB.prepare("SELECT last_seen_at AS t FROM devices WHERE id = ?1").bind(a.deviceId).first<{ t: number }>())!.t;
    expect(t1).toBeGreaterThan(Date.now() - 10_000);
    await new Promise((r) => setTimeout(r, 20));
    await call("/api/me", { token: a.access });
    const t2 = (await env.DB.prepare("SELECT last_seen_at AS t FROM devices WHERE id = ?1").bind(a.deviceId).first<{ t: number }>())!.t;
    expect(t2).toBe(t1); // throttled
    await env.DB.prepare("UPDATE devices SET last_seen_at = ?1 WHERE id = ?2").bind(Date.now() - 61_000, a.deviceId).run();
    await call("/api/me", { token: a.access });
    const t3 = (await env.DB.prepare("SELECT last_seen_at AS t FROM devices WHERE id = ?1").bind(a.deviceId).first<{ t: number }>())!.t;
    expect(t3).toBeGreaterThan(t1 - 1);
    expect(Date.now() - t3).toBeLessThan(10_000);
  });

  it("a computer connected again: its new report replaces what its old record reported", async () => {
    const old = await enrollDevice("shop-pc");
    const other = await enrollDevice("other-pc");
    const pid = await newProfile(old, "Shop");
    const put = (d: Dev, over: Record<string, unknown>) => call("/api/devices/me/variants", { method: "PUT", token: d.access, json: [variant(pid, over)] });
    await put(old, { conflicts: 7 });
    await put(other, { conflicts: 1 });
    const again = await enrollDevice("shop-pc");
    const rows = async (d: Dev) => (await env.DB.prepare("SELECT conflicts FROM device_variants WHERE device_id = ?1").bind(d.deviceId).all()).results.length;
    // while the old record is still heard from after the new one was made, both are computers and both stay
    await env.DB.prepare("UPDATE devices SET last_seen_at = created_at + 100000000 WHERE id = ?1").bind(old.deviceId).run();
    await put(again, {});
    expect(await rows(old)).toBe(1);
    await env.DB.prepare("UPDATE devices SET last_seen_at = ?2 WHERE id = ?1").bind(old.deviceId, Date.now() - 3 * 86_400_000).run();
    await put(again, {});
    expect(await rows(old)).toBe(0);
    expect(await rows(other)).toBe(1); // another computer's report is its own
    expect(await rows(again)).toBe(1);
  });
});

describe("snapshot history", () => {
  it("admin and device lists: device names, merge parents, paging with before/limit", async () => {
    const a = await enrollDevice("alpha");
    const b = await enrollDevice("beta");
    const pid = await newProfile(a);
    const s1 = await commit(a, pid, "common", null);
    await new Promise((r) => setTimeout(r, 3));
    const s2 = await commit(b, pid, "common", s1.id, { merge_parent: s1.id });
    await new Promise((r) => setTimeout(r, 3));
    const s3 = await commit(a, pid, "common", s2.id);

    const all = await jsonOf(await call(`/app/api/profiles/${pid}/layers/common/snapshots`, { as: USER }));
    expect(all.snapshots.map((s: any) => s.id)).toEqual([s3.id, s2.id, s1.id]);
    expect(all.head).toBe(s3.id);
    const m = all.snapshots.find((s: any) => s.id === s2.id);
    expect(m).toMatchObject({ parent_id: s1.id, merge_parent_id: s1.id, device_name: "beta", size: 100 });
    expect(all.snapshots[0].manifest_blob).toBeUndefined(); // admin view: no blob ids
    expect(all.next_before).toBeNull();

    const p1 = await jsonOf(await call(`/app/api/profiles/${pid}/layers/common/snapshots?limit=2`, { as: USER }));
    expect(p1.snapshots).toHaveLength(2);
    expect(p1.next_before).toBe(s2.id);
    const p2 = await jsonOf(await call(`/app/api/profiles/${pid}/layers/common/snapshots?limit=2&before=${p1.next_before}`, { as: USER }));
    expect(p2.snapshots.map((s: any) => s.id)).toEqual([s1.id]);

    expect((await call(`/app/api/profiles/${pid}/layers/common/snapshots?before=nope`, { as: USER })).status).toBe(400);
    expect((await call(`/app/api/profiles/${pid}/layers/common/snapshots?limit=x`, { as: USER })).status).toBe(400);
    expect((await call(`/app/api/profiles/${pid}/layers/bogus/snapshots`, { as: USER })).status).toBe(400);
    expect((await call(`/app/api/profiles/${"0".repeat(26)}/layers/common/snapshots`, { as: USER })).status).toBe(404);

    const dev = await jsonOf(await call(`/api/profiles/${pid}/layers/common/snapshots?limit=1`, { token: a.access }));
    expect(dev.snapshots[0].manifest_blob).toMatch(/^[0-9a-f]{64}$/); // the agent needs it
    expect(dev.snapshots[0].device_name).toBe("alpha");
  });
});

describe("what a request writes about its computer", () => {
  const row = (id: string) =>
    env.DB.prepare("SELECT last_seen_at AS seen, agent_version AS version FROM devices WHERE id = ?1").bind(id).first<{ seen: number; version: string | null }>();
  it("nothing while fresh, in the background once a minute old, at once when the version changed", async () => {
    const d = await enrollDevice();
    const background: Promise<unknown>[] = [];
    const me = async (version: string) => {
      const headers = { authorization: `Bearer ${d.access}`, "user-agent": `foxsync-agent/${version}` };
      const r = await worker.fetch(new Request(ORIGIN + "/api/me", { headers }), baseEnv(), { waitUntil: (p) => void background.push(p) } as ExecutionContext);
      expect(r.status).toBe(200);
    };
    await me("1.0.0"); // new version: written before the answer
    expect(background).toHaveLength(0);
    expect((await row(d.deviceId))!.version).toBe("1.0.0");
    await me("1.0.0"); // fresh: nothing to write
    expect(background).toHaveLength(0);
    const old = Date.now() - 61_000;
    await env.DB.prepare("UPDATE devices SET last_seen_at = ?1 WHERE id = ?2").bind(old, d.deviceId).run();
    await me("1.0.0");
    expect(background).toHaveLength(1);
    await Promise.all(background);
    expect((await row(d.deviceId))!.seen).toBeGreaterThan(old);
    await me("1.0.1");
    expect(background).toHaveLength(1);
    expect((await row(d.deviceId))!.version).toBe("1.0.1");
  });
});
