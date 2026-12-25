import { env } from "cloudflare:workers";
import { describe, expect, it } from "vitest";
import { MAX_QUERY, cursorValues, encodeCursor, foldSql, foldText, pageOf, parsePage, searchWords } from "../../src/paging";
import { b64url } from "../../src/util";

const page = (query: string, o = { max: 200, dflt: 50 }) => parsePage(new URL("https://example.org/x" + query), o);
const code = (c: string) => expect.objectContaining({ status: 400, code: c });

describe("parsePage", () => {
  it("has a default, and nothing to search or continue", () => {
    expect(page("")).toEqual({ q: null, limit: 50, cursor: null });
    expect(page("?q=%20%20&cursor=")).toEqual({ q: null, limit: 50, cursor: null });
  });
  it("keeps the limit between 1 and the list's maximum", () => {
    expect(page("?limit=1").limit).toBe(1);
    expect(page("?limit=0").limit).toBe(1);
    expect(page("?limit=200").limit).toBe(200);
    expect(page("?limit=9999").limit).toBe(200);
    expect(page("?limit=30", { max: 10, dflt: 5 }).limit).toBe(10);
    for (const bad of ["x", "-1", "1.5", "", "100000"]) expect(() => page("?limit=" + bad)).toThrow(code("invalid_limit"));
  });
  it("takes a search of at most 100 characters after trimming", () => {
    expect(page("?q=%20" + "a".repeat(MAX_QUERY) + "%20").q).toBe("a".repeat(MAX_QUERY));
    expect(() => page("?q=" + "a".repeat(MAX_QUERY + 1))).toThrow(code("invalid_query"));
  });
});

describe("search", () => {
  it("splits into at most five folded words", () => {
    expect(searchWords(null)).toEqual([]);
    expect(searchWords("Kari  EXAMPLE\tÅs")).toEqual(["kari", "example", "ås"]);
    expect(searchWords("a b c d e f g")).toEqual(["a", "b", "c", "d", "e"]);
  });
  it("folds the same way in SQL and in TypeScript, æøå included", async () => {
    for (const s of ["ÅS ØSTRE ÆRE", "Ärger Öl Über Éte", "Mixed_Case%", "ÀÇ stays"]) {
      const row = await env.DB.prepare(`SELECT ${foldSql("?1")} AS f`).bind(s).first<{ f: string }>();
      expect(row!.f).toBe(foldText(s));
    }
    expect(foldText("ÅS ØSTRE ÆRE ÄÖÜÉ")).toBe("ås østre ære äöüé");
  });
  it("finds 'Ås' by 'ås' and every word must match", async () => {
    const find = async (q: string) => {
      const words = searchWords(q);
      const where = words.map((_, i) => `instr(${foldSql("name")}, ?${i + 1}) > 0`).join(" AND ");
      const r = await env.DB.prepare(`WITH t(name) AS (VALUES ('Ås Østby'), ('Kari Example'), ('100% sure')) SELECT name FROM t WHERE ${where}`).bind(...words).all<{ name: string }>();
      return r.results.map((x) => x.name);
    };
    expect(await find("ås")).toEqual(["Ås Østby"]);
    expect(await find("ØST ÅS")).toEqual(["Ås Østby"]);
    expect(await find("ås kari")).toEqual([]);
    expect(await find("%")).toEqual(["100% sure"]);
  });
});

describe("cursors", () => {
  it("come back as they were given, also with letters beyond ASCII", () => {
    const v = ["Ås Østby 😀", 1735689600000, null];
    const p = page("?cursor=" + encodeCursor(v));
    expect(p.cursor).toEqual(v);
    expect(cursorValues(p.cursor!, ["string", "number", "string?"])).toEqual(v);
  });
  it("refuse anything that was tampered with", () => {
    const raw = (s: string) => b64url(new TextEncoder().encode(s));
    const bad = ["%20", "!!", "a", raw("not json"), raw('{"a":1}'), raw("[]"), raw("[1,2,3,4,5,6,7,8,9]"), raw("[[1]]"), raw("[{}]"), raw("[true]"), raw("[1e999]"), b64url(new Uint8Array([0x5b, 0x22, 0xff, 0x22, 0x5d])), "A".repeat(2001), encodeCursor(["x"]).slice(0, -2)];
    for (const c of bad) expect(() => page("?cursor=" + c), c).toThrow(code("invalid_cursor"));
  });
  it("must have the count and types the list sorts by", () => {
    for (const c of [["a"], ["a", 1, 2], [1, 1], ["a", "1"], ["a", null], [null, 1]]) {
      expect(() => cursorValues(c, ["string", "number"]), JSON.stringify(c)).toThrow(code("invalid_cursor"));
    }
  });
});

describe("pageOf", () => {
  const key = (n: number) => [n, "id" + n];
  it("has no next page when no more than the limit came", () => {
    expect(pageOf([], 2, key)).toEqual({ rows: [], next_cursor: null });
    expect(pageOf([1, 2], 2, key)).toEqual({ rows: [1, 2], next_cursor: null });
  });
  it("drops the extra row and points at the last one kept", () => {
    expect(pageOf([1, 2, 3], 2, key)).toEqual({ rows: [1, 2], next_cursor: encodeCursor([2, "id2"]) });
  });
});
