import { env } from "cloudflare:workers";
import { describe, expect, it } from "vitest";
import { MIGRATIONS } from "../../src/migrations";
import { ensureSchema, resetSchemaMemo, runMigrations } from "../../src/schema";
import { USER, call, enrollDevice, ensureKey, jsonOf, newProfile, putBlob } from "./helpers";

const NEW = { "user-agent": "foxsync-agent/0.11.0 (linux)" };
const OLD = { "user-agent": "foxsync-agent/0.10.9 (linux)" };

async function commit(d: any, pid: string, layer: string, base: string | null, headers: Record<string, string> = NEW) {
  const manifest = await putBlob(d);
  return call(`/api/profiles/${pid}/layers/${layer}/commits`, { method: "POST", token: d.access, headers, json: { base, manifest_blob: manifest, size: 10, blobs: [] } });
}

describe("the Chromium browser family (migration 0018)", () => {
  it("the schema has no layer or family CHECK any more and profiles have a family", async () => {
    await ensureSchema(env as unknown as Cloudflare.Env);
    const db = (env as unknown as Cloudflare.Env).DB;
    const sql = (await db.prepare("SELECT name, sql FROM sqlite_master WHERE name IN ('snapshots','layer_heads','device_variants')").all<{ name: string; sql: string }>()).results;
    expect(sql.length).toBe(3);
    for (const t of sql) expect(t.sql).not.toMatch(/CHECK/i);
    const cols = (await db.prepare("PRAGMA table_info(profiles)").all<{ name: string }>()).results.map((c) => c.name);
    expect(cols).toContain("family");
    expect(MIGRATIONS.map((m) => m.name)).toContain("0018_chromium_family.sql");
  });

  it("a profile has a family (default gecko); layers of every Chromium browser take commits", async () => {
    const d = await enrollDevice("laptop");
    await ensureKey(d);
    const mk = async (family?: string) =>
      call("/api/profiles", { method: "POST", token: d.access, headers: NEW, json: family === undefined ? { name: "P" } : { name: "P", family } });
    expect((await jsonOf(await mk())).family).toBe("gecko");
    expect((await jsonOf(await mk("gecko"))).family).toBe("gecko");
    expect((await mk("netscape")).status).toBe(400);
    const made = await jsonOf(await mk("chromium"));
    expect(made.family).toBe("chromium");
    const pid = made.id as string;
    const list = await jsonOf(await call("/api/profiles", { token: d.access, headers: NEW }));
    const p = list.profiles.find((x: any) => x.id === pid);
    expect(p.family).toBe("chromium");
    expect(Object.keys(p.heads)).toEqual(expect.arrayContaining(["common", "firefox", "waterfox", "chromium", "chrome", "brave", "vivaldi", "edge", "opera", "operagx"]));
    for (const layer of ["common", "chromium", "chrome", "brave", "vivaldi", "edge", "opera", "operagx"]) {
      expect((await commit(d, pid, layer, null)).status).toBe(201);
    }
    // the layers of the other family are refused for this profile
    for (const layer of ["firefox", "waterfox"]) expect((await commit(d, pid, layer, null)).status).toBe(400);
    expect((await call(`/api/profiles/${pid}/layers/netscape/head`, { token: d.access })).status).toBe(400);
    const heads = (await jsonOf(await call("/api/profiles", { token: d.access, headers: NEW }))).profiles.find((x: any) => x.id === pid).heads;
    expect(heads.brave).toMatch(/^[0-9A-Z]{26}$/);
    expect(heads.firefox).toBeNull();
    // the admin overview shows the family too
    const ov = await jsonOf(await call("/app/api/overview", { as: USER }));
    expect(ov.profiles.find((x: any) => x.id === pid).family).toBe("chromium");
  });

  it("devices report Chromium variants", async () => {
    const d = await enrollDevice("desktop");
    const pid = await newProfile(d, "Work");
    const put = (family: string) =>
      call("/api/devices/me/variants", {
        method: "PUT",
        token: d.access,
        json: [{ profile_id: pid, family, local_name: "Default", last_push_at: null, last_apply_at: null, pending_remote: false, in_use: false, guard: null, conflicts: 0 }],
      });
    for (const f of ["chromium", "chrome", "brave", "vivaldi", "edge", "opera", "operagx", "firefox"]) expect((await put(f)).status).toBe(200);
    expect((await put("netscape")).status).toBe(400);
  });

  it("a Firefox profile takes no Chromium layer; an old or unknown agent never sees or writes a Chromium profile", async () => {
    const d = await enrollDevice("mixed");
    await ensureKey(d);
    const gecko = await newProfile(d, "Fx");
    for (const layer of ["chromium", "chrome", "brave", "vivaldi", "edge", "opera", "operagx"]) expect((await commit(d, gecko, layer, null, OLD)).status).toBe(400);
    expect((await commit(d, gecko, "firefox", null, OLD)).status).toBe(201);
    const made = await jsonOf(await call("/api/profiles", { method: "POST", token: d.access, headers: NEW, json: { name: "Cr", family: "chromium" } }));
    const cr = made.id as string;
    expect((await commit(d, cr, "chromium", null)).status).toBe(201);
    for (const h of [OLD, {}, { "user-agent": "foxsync-agent/0" }, { "user-agent": "foxsync-agent/0.2.0-dev (linux)" }]) {
      expect((await commit(d, cr, "common", null, h)).status).toBe(403);
      const ids = (await jsonOf(await call("/api/profiles", { token: d.access, headers: h }))).profiles.map((p: any) => p.id);
      expect(ids).toContain(gecko);
      expect(ids).not.toContain(cr);
    }
    // 0.11 builds (also branch test builds) see it
    for (const v of ["0.11.0", "0.11.0-b.2", "0.12.1", "1.0.0"]) {
      const ids = (await jsonOf(await call("/api/profiles", { token: d.access, headers: { "user-agent": `foxsync-agent/${v} (linux)` } }))).profiles.map((p: any) => p.id);
      expect(ids).toContain(cr);
    }
    // the web app lists everything
    expect((await jsonOf(await call("/app/api/profiles", { as: USER }))).profiles.map((p: any) => p.id)).toContain(cr);
  });

  it("the device overview hides Chromium profiles from agents below 0.11 and from unknown ones", async () => {
    const d = await enrollDevice("ov");
    await ensureKey(d);
    const cr = (await jsonOf(await call("/api/profiles", { method: "POST", token: d.access, headers: NEW, json: { name: "Cr", family: "chromium" } }))).id as string;
    const fx = await newProfile(d, "Fx");
    expect((await commit(d, cr, "brave", null)).status).toBe(201);
    const ids = async (h: Record<string, string>) => (await jsonOf(await call("/api/overview", { token: d.access, headers: h }))).profiles.map((p: any) => p.id);
    for (const h of [OLD, {}, { "user-agent": "foxsync-agent/0.2.0-dev (linux)" }]) {
      const got = await ids(h);
      expect(got).toContain(fx);
      expect(got).not.toContain(cr);
    }
    expect(await ids(NEW)).toContain(cr);
    expect((await jsonOf(await call("/app/api/overview", { as: USER }))).profiles.map((p: any) => p.id)).toContain(cr);
  });

  it("a Firefox profile keeps working next to it (old agents send no family)", async () => {
    const d = await enrollDevice("old");
    const pid = await newProfile(d, "Old");
    expect((await commit(d, pid, "waterfox", null)).status).toBe(201);
    resetSchemaMemo();
  });
});

describe("the mapped layer (settings some browsers share)", () => {
  it("is listed, counted, has versions and goes with the profile; a Firefox profile takes none", async () => {
    const d = await enrollDevice("mapped");
    await ensureKey(d);
    const made = await jsonOf(await call("/api/profiles", { method: "POST", token: d.access, headers: NEW, json: { name: "Cr", family: "chromium" } }));
    const pid = made.id as string;
    expect((await commit(d, pid, "mapped", null)).status).toBe(201);
    expect((await commit(d, await newProfile(d, "Fx"), "mapped", null)).status).toBe(400);
    const listed = (await jsonOf(await call("/api/profiles", { token: d.access, headers: NEW }))).profiles.find((x: any) => x.id === pid);
    expect(listed.heads.mapped).toMatch(/^[0-9A-Z]{26}$/);
    const layer = (await jsonOf(await call("/app/api/overview", { as: USER }))).profiles.find((x: any) => x.id === pid).layers.mapped;
    expect(layer).toMatchObject({ head: listed.heads.mapped, size: 10, commits: 1 });
    const versions = await jsonOf(await call(`/app/api/profiles/${pid}/layers/mapped/snapshots`, { as: USER }));
    expect(versions.snapshots.map((x: any) => x.id)).toContain(listed.heads.mapped);
    const db = (env as unknown as Cloudflare.Env).DB;
    const rows = async () => (await db.prepare("SELECT COUNT(*) AS n FROM snapshots WHERE profile_id = ?1 AND layer = 'mapped'").bind(pid).first<{ n: number }>())!.n;
    expect(await rows()).toBe(1);
    expect((await call(`/app/api/profiles/${pid}`, { method: "PATCH", as: USER, json: { deleted: true } })).status).toBe(200);
    expect((await call(`/app/api/profiles/${pid}`, { method: "DELETE", as: USER, json: {} })).status).toBe(200);
    expect(await rows()).toBe(0);
  });
});

describe("migration 0018 keeps the data of the tables it rebuilds", () => {
  it("rows, indexes and columns survive", async () => {
    const db = (env as unknown as Cloudflare.Env).DB;
    const objs = (await db.prepare("SELECT type, name FROM sqlite_master WHERE name NOT LIKE 'sqlite%'").all<{ type: string; name: string }>()).results.filter((o) => !o.name.toLowerCase().startsWith("_cf_"));
    await db.exec("PRAGMA foreign_keys = OFF");
    for (const o of objs) if (o.type === "view") await db.exec(`DROP VIEW IF EXISTS "${o.name}"`);
    for (const o of objs) if (o.type === "table") await db.exec(`DROP TABLE IF EXISTS "${o.name}"`);
    resetSchemaMemo();
    await runMigrations(db, MIGRATIONS.slice(0, -1));
    const ulid = (c: string) => c.repeat(26);
    await db.prepare("INSERT INTO snapshots (id, profile_id, layer, parent_id, device_id, created_at, size, manifest_blob, ref_parent, ref_base) VALUES (?1,?2,'waterfox',NULL,'dev',5,77,'abc','pp',0)").bind(ulid("1"), ulid("2")).run();
    await db.prepare("INSERT INTO layer_heads (profile_id, layer, snapshot_id, updated_at) VALUES (?1,'common',?2,9)").bind(ulid("2"), ulid("1")).run();
    await db.prepare("INSERT INTO device_variants (device_id, profile_id, family, local_name, conflicts, reported_at) VALUES ('dev',?1,'firefox','x',3,4)").bind(ulid("2")).run();
    await runMigrations(db);
    const s = await db.prepare("SELECT layer, size, ref_parent, ref_base, manifest_blob FROM snapshots WHERE id = ?1").bind(ulid("1")).first<any>();
    expect(s).toEqual({ layer: "waterfox", size: 77, ref_parent: "pp", ref_base: 0, manifest_blob: "abc" });
    expect((await db.prepare("SELECT snapshot_id, updated_at FROM layer_heads WHERE layer='common'").first<any>())).toEqual({ snapshot_id: ulid("1"), updated_at: 9 });
    expect((await db.prepare("SELECT conflicts, reported_at FROM device_variants").first<any>())).toEqual({ conflicts: 3, reported_at: 4 });
    const idx = (await db.prepare("SELECT name FROM sqlite_master WHERE type='index' AND tbl_name='snapshots'").all<{ name: string }>()).results.map((r) => r.name);
    for (const n of ["snapshots_layer", "snapshots_manifest", "snapshots_ref_parent", "snapshots_created", "snapshots_legacy"]) expect(idx).toContain(n);
    await db.prepare("INSERT INTO layer_heads (profile_id, layer, snapshot_id, updated_at) VALUES (?1,'brave',?2,9)").bind(ulid("2"), ulid("1")).run();
    resetSchemaMemo();
  });
});
