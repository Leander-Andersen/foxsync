// One way to search and page, used by every list: ?q=, ?limit=, ?cursor=. Cursors are keyset (the last row's sort value
// and id), never OFFSET. A request without ?limit comes from a page that is still open from before lists were paged:
// the list's handler answers it as it always did.
import { b64url, b64urlDecode, bad } from "./util";

export interface Page {
  /** the search text, trimmed; null when there is none */
  q: string | null;
  limit: number;
  /** what the list's encodeCursor was given; check it with cursorValues before use */
  cursor: unknown[] | null;
}

export const MAX_QUERY = 100;
export const MAX_WORDS = 5;
const MAX_CURSOR_CHARS = 2000;
const MAX_CURSOR_VALUES = 8;

export function parsePage(url: URL, o: { max: number; dflt: number }): Page {
  const q = (url.searchParams.get("q") ?? "").trim();
  if (q.length > MAX_QUERY) bad("invalid_query");
  const lim = url.searchParams.get("limit");
  let limit = o.dflt;
  if (lim !== null) {
    if (!/^\d{1,4}$/.test(lim)) bad("invalid_limit");
    limit = Math.min(Math.max(parseInt(lim, 10), 1), o.max);
  }
  const c = url.searchParams.get("cursor");
  return { q: q === "" ? null : q, limit, cursor: c === null || c === "" ? null : decodeCursor(c) };
}

/**
 * The words of a search, folded and ready to bind: split on white space, the first MAX_WORDS. Every word must match
 * somewhere (AND): `instr(<foldSql(col)>, ?n) > 0` per word. No LIKE: D1 refuses patterns over 50 bytes, and % and _
 * would need escaping. A list binds at most 100 parameters per statement.
 */
export function searchWords(q: string | null): string[] {
  return q === null ? [] : foldText(q).split(/\s+/).filter((w) => w !== "").slice(0, MAX_WORDS);
}

// SQLite's lower() knows a to z only; these are folded as well. foldSql and foldText must do exactly the same.
const EXTRA = ["Æ", "Ø", "Å", "Ä", "Ö", "Ü", "É"];
const FOLDED = new RegExp(`[A-Z${EXTRA.join("")}]`, "g");

/** SQL expression: `col` in lower case. `col` is a column name from the code, never input. */
export function foldSql(col: string): string {
  return EXTRA.reduce((sql, c) => `replace(${sql}, '${c}', '${c.toLowerCase()}')`, `lower(${col})`);
}

export function foldText(s: string): string {
  return s.replace(FOLDED, (c) => c.toLowerCase());
}

export function encodeCursor(v: (string | number | null)[]): string {
  return b64url(new TextEncoder().encode(JSON.stringify(v)));
}

/** A cursor is untrusted input. */
function decodeCursor(s: string): unknown[] {
  if (s.length > MAX_CURSOR_CHARS || !/^[A-Za-z0-9_-]+$/.test(s)) bad("invalid_cursor");
  let v: unknown;
  try {
    v = JSON.parse(new TextDecoder("utf-8", { fatal: true, ignoreBOM: false }).decode(b64urlDecode(s)));
  } catch {
    bad("invalid_cursor");
  }
  if (!Array.isArray(v) || v.length < 1 || v.length > MAX_CURSOR_VALUES) bad("invalid_cursor");
  for (const x of v) if (x !== null && typeof x !== "string" && !Number.isFinite(x)) bad("invalid_cursor");
  return v;
}

export type CursorType = "string" | "number" | "string?" | "number?";

/** The cursor's values, when there are exactly as many as the list sorts by and each has its type ("?" allows null). */
export function cursorValues(cursor: unknown[], types: CursorType[]): (string | number | null)[] {
  if (cursor.length !== types.length) bad("invalid_cursor");
  return types.map((t, i) => {
    const v = cursor[i];
    if (v === null && t.endsWith("?")) return null;
    if (typeof v !== t.replace("?", "")) bad("invalid_cursor");
    return v as string | number;
  });
}

/** `rows` were fetched with LIMIT limit + 1: the page, and the cursor of its last row when there are more. */
export function pageOf<T>(rows: T[], limit: number, key: (t: T) => (string | number | null)[]): { rows: T[]; next_cursor: string | null } {
  if (rows.length <= limit) return { rows, next_cursor: null };
  const page = rows.slice(0, limit);
  return { rows: page, next_cursor: encodeCursor(key(page[page.length - 1]!)) };
}
