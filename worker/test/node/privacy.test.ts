import { readFileSync, readdirSync } from "node:fs";
import path from "node:path";
import { describe, expect, it } from "vitest";
import { ROWS, markdownTable, requestLogText } from "../../src/privacyData";

// The privacy table is complete and docs/PRIVACY.md carries the same one (design section 113).

const root = path.join(import.meta.dirname, "../..");
const read = (f: string) => readFileSync(path.join(root, f), "utf8");
const created = (sql: string) => [...sql.replace(/--[^\n]*/g, "").matchAll(/CREATE TABLE (?:IF NOT EXISTS )?(\w+)/g)].map((m) => m[1]!);
const covered = new Set(ROWS.flatMap((r) => r.tables));

/** Every table that exists: the migrations', the diagnostics database's and a Durable Object's own. */
function tables(): string[] {
  const all = new Set<string>(["d1_migrations"]);
  for (const f of readdirSync(path.join(root, "migrations")).sort()) {
    const sql = read("migrations/" + f).replace(/--[^\n]*/g, "");
    for (const t of created(sql)) all.add(t);
    for (const m of sql.matchAll(/DROP TABLE (?:IF EXISTS )?(\w+)/g)) all.delete(m[1]!);
    for (const m of sql.matchAll(/ALTER TABLE (\w+) RENAME TO (\w+)/g)) {
      all.delete(m[1]!);
      all.add(m[2]!);
    }
  }
  for (const t of created(read("src/diag/store.ts"))) all.add("diag:" + t);
  for (const t of created(read("src/do.ts"))) all.add("object:" + t);
  return [...all].sort();
}

describe("the privacy table", () => {
  it("covers every database table", () => {
    expect(tables().filter((t) => !covered.has(t))).toEqual([]);
  });

  it("names no table that does not exist", () => {
    const real = new Set(tables());
    expect([...covered].filter((t) => !real.has(t))).toEqual([]);
  });

  it("is the one in docs/PRIVACY.md", () => {
    const doc = read("../docs/PRIVACY.md");
    const part = doc.split("<!-- table -->\n")[1]?.split("<!-- /table -->")[0];
    expect(part).toBe(markdownTable());
  });

  it("says about request logs what wrangler.toml does", () => {
    const toml = read("wrangler.toml");
    const on = /\[observability\.logs\]\s*\nenabled = (true|false)/.exec(toml)![1] === "true";
    const said = /^REQUEST_LOGS = "(\w+)"/m.exec(toml)![1];
    expect(said).toBe(on ? "full" : "off");
    expect(requestLogText(said)).toContain(on ? "IP address" : "off");
  });
});
