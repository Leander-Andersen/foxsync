import { env } from "cloudflare:workers";
import { beforeEach, describe, expect, it } from "vitest";
import { MIGRATIONS } from "../../src/migrations";
import { ensureSchema, resetSchemaMemo, runMigrations } from "../../src/schema";
import { baseEnv, call } from "./helpers";

const db = () => (env as unknown as Cloudflare.Env).DB;
const TRACK = "CREATE TABLE d1_migrations (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT UNIQUE, applied_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP NOT NULL)";

async function wipe() {
  const objs = (await db().prepare("SELECT type, name FROM sqlite_master WHERE name NOT LIKE 'sqlite%'").all<{ type: string; name: string }>()).results.filter((o) => !o.name.toLowerCase().startsWith("_cf_"));
  await db().exec("PRAGMA foreign_keys = OFF");
  for (const o of objs) if (o.type === "view") await db().exec(`DROP VIEW IF EXISTS "${o.name}"`);
  for (const o of objs) if (o.type === "table") await db().exec(`DROP TABLE IF EXISTS "${o.name}"`);
}
const applied = async () => (await db().prepare("SELECT name FROM d1_migrations ORDER BY id").all<{ name: string }>()).results.map((r) => r.name);
const tableNames = async () => (await db().prepare("SELECT name FROM sqlite_master WHERE type = 'table'").all<{ name: string }>()).results.map((r) => r.name);

describe("self-applying migrations", () => {
  beforeEach(async () => {
    await wipe();
    resetSchemaMemo();
  });

  it("applies every migration to a fresh database and records them", async () => {
    await runMigrations(db());
    expect(await applied()).toEqual(MIGRATIONS.map((m) => m.name));
    const t = await tableNames();
    for (const n of ["devices", "profiles", "device_variants", "accounts", "account_keys"]) expect(t).toContain(n);
    await runMigrations(db()); // idempotent
    expect(await applied()).toEqual(MIGRATIONS.map((m) => m.name));
  });

  it("only applies what wrangler has not (0001 + 0002 recorded by `d1 migrations apply`)", async () => {
    await db().exec(TRACK);
    for (const m of MIGRATIONS.slice(0, 2)) {
      for (const s of (await import("../../src/sqlsplit")).splitSql(m.sql)) await db().prepare(s).run();
      await db().prepare("INSERT INTO d1_migrations (name) VALUES (?)").bind(m.name).run();
    }
    expect(await tableNames()).not.toContain("accounts");
    await runMigrations(db());
    expect(await applied()).toEqual(MIGRATIONS.map((m) => m.name));
    expect(await tableNames()).toContain("accounts");
  });

  it("two concurrent runners apply each file exactly once", async () => {
    await Promise.all([runMigrations(db()), runMigrations(db())]);
    expect(await applied()).toEqual(MIGRATIONS.map((m) => m.name));
    // 0003 seeds the default account only if there is data; a double apply would have failed on CREATE TABLE
    await Promise.all([runMigrations(db()), runMigrations(db()), runMigrations(db())]);
    expect(await applied()).toEqual(MIGRATIONS.map((m) => m.name));
  });

  it("a failing migration rolls back whole, then 503 for requests, and is retried on the next one", async () => {
    await runMigrations(db());
    const bad = [...MIGRATIONS, { name: "9999_bad.sql", sql: "CREATE TABLE ok_before (x INT); INSERT INTO no_such_table VALUES (1);" }];
    await expect(runMigrations(db(), bad)).rejects.toThrow();
    expect(await applied()).toEqual(MIGRATIONS.map((m) => m.name)); // not recorded
    expect(await tableNames()).not.toContain("ok_before"); // rolled back

    // request path: break the tracking table (a view cannot be inserted into), expect a clean 503
    await db().exec("DROP TABLE d1_migrations");
    await db().exec("CREATE VIEW d1_migrations AS SELECT 1 AS id, 'x' AS name, 'x' AS applied_at WHERE 0");
    const r = await call("/api/me", {}, baseEnv());
    expect(r.status).toBe(503);
    const text = await r.text();
    expect(JSON.parse(text)).toEqual({ error: "schema_migration_failed" });
    expect(text).not.toMatch(/CREATE|INSERT|d1_migrations/i);

    // fixed: the very next request retries (memo was not kept) and gets past the schema step
    await db().exec("DROP VIEW d1_migrations");
    await wipe();
    const r2 = await call("/api/me", {}, baseEnv());
    expect(r2.status).toBe(401);
    expect(await applied()).toEqual(MIGRATIONS.map((m) => m.name));
  });

  it("ensureSchema runs once per isolate", async () => {
    await ensureSchema(baseEnv());
    await db().exec("DROP TABLE d1_migrations");
    await ensureSchema(baseEnv()); // memoised: does not look again
    expect(await tableNames()).not.toContain("d1_migrations");
  });

  it("policy and install.sh do not need D1", async () => {
    await wipe();
    expect((await call("/policy")).status).toBe(200);
    expect((await tableNames()).filter((n) => !n.startsWith("_cf_") && n !== "sqlite_sequence")).toEqual([]);
  });
});
