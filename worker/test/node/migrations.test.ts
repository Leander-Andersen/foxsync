import { readdirSync, readFileSync } from "node:fs";
import { resolve } from "node:path";
import { describe, expect, it } from "vitest";
import { splitSql } from "../../src/sqlsplit";

const dir = resolve(import.meta.dirname, "../../migrations");
const files = readdirSync(dir).filter((f) => f.endsWith(".sql")).sort();

describe("migration bundle", () => {
  it("src/migrations.ts lists every file in migrations/, in order, with the right content", async () => {
    // vite has no sql loader in the node project: read the source instead of importing it
    const src = readFileSync(resolve(import.meta.dirname, "../../src/migrations.ts"), "utf8");
    const listed = [...src.matchAll(/\{ name: "([^"]+)", sql: \w+ \}/g)].map((m) => m[1]);
    expect(listed).toEqual(files);
    for (const f of files) expect(src).toContain(`../migrations/${f}"`);
    expect(files.every((f) => /^\d{4}_[a-z0-9_]+\.sql$/.test(f))).toBe(true);
  });

  it("every real migration splits into plain statements", () => {
    for (const f of files) {
      const st = splitSql(readFileSync(resolve(dir, f), "utf8"));
      expect(st.length).toBeGreaterThan(0);
      for (const s of st) expect(s).toMatch(/^(CREATE|ALTER|INSERT|UPDATE|DROP|DELETE|WITH)\b/i);
    }
  });
});

describe("splitSql", () => {
  it("splits on semicolons and drops comments and blanks", () => {
    expect(splitSql("-- head; x\nCREATE TABLE a (x INT); -- tail;\n\nCREATE TABLE b (y INT);\n")).toEqual([
      "CREATE TABLE a (x INT)",
      "CREATE TABLE b (y INT)",
    ]);
  });
  it("keeps semicolons and comment markers inside strings", () => {
    expect(splitSql("INSERT INTO t VALUES ('a;b', 'it''s -- not a comment', \"c;d\"); SELECT 1")).toEqual([
      "INSERT INTO t VALUES ('a;b', 'it''s -- not a comment', \"c;d\")",
      "SELECT 1",
    ]);
  });
  it("drops block comments", () => {
    expect(splitSql("SELECT /* a; b */ 1; /* only */")).toEqual(["SELECT   1"]);
  });
  it("keeps a trigger body in one statement", () => {
    const t = "CREATE TRIGGER tr AFTER INSERT ON t BEGIN UPDATE t SET a = CASE WHEN 1 THEN 2 END; DELETE FROM u; END";
    expect(splitSql(`${t}; SELECT 1;`)).toEqual([t, "SELECT 1"]);
  });
  it("does not mistake words like BEGINNING or ENDED for keywords", () => {
    const t = "CREATE TRIGGER tr AFTER INSERT ON t BEGIN UPDATE t SET beginning = 1, ended = 2; END";
    expect(splitSql(`${t};SELECT 1`)).toEqual([t, "SELECT 1"]);
  });
  it("handles a missing trailing semicolon and empty input", () => {
    expect(splitSql("SELECT 1")).toEqual(["SELECT 1"]);
    expect(splitSql(" \n-- nothing\n")).toEqual([]);
  });
});
