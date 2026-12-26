// Reading a user list saved as CSV (a Microsoft export, or any spreadsheet), in the browser: the file is never uploaded.
// Pure: no DOM, tested by tests/csv.mjs with the files in tests/csv/. Everything taken from the file is text and is only
// ever shown as text.

export const MAX_BYTES = 5 * 1024 * 1024;
export const MAX_ROWS = 10_000;

export type CsvProblem = "too_large" | "too_many_rows" | "empty" | "excel" | "not_text" | "open_quote";

export const PROBLEM_TEXT: Record<CsvProblem, string> = {
  too_large: "The file is larger than 5 MB. Export only the people you want to invite.",
  too_many_rows: "The file has more than 10,000 rows. Split it into several files.",
  empty: "The file has no rows with people in them.",
  excel: "That is an Excel workbook. In Excel, choose File, Save as, and the type CSV.",
  not_text: "That is not a CSV file. Choose a file with rows of text, separated by commas, semicolons or tabs.",
  open_quote: "A quote in the file is never closed, so the rows cannot be told apart. Export the file again.",
};

export class CsvError extends Error {
  problem: CsvProblem;
  constructor(problem: CsvProblem) {
    super(PROBLEM_TEXT[problem]);
    this.problem = problem;
  }
}

export type Encoding = "UTF-8" | "UTF-16" | "Windows-1252";

export function decode(bytes: Uint8Array): { text: string; encoding: Encoding } {
  if (bytes.length > MAX_BYTES) throw new CsvError("too_large");
  if (bytes[0] === 0x50 && bytes[1] === 0x4b && bytes[2] === 3 && bytes[3] === 4) throw new CsvError("excel");
  const as = (label: string, encoding: Encoding) => ({ text: new TextDecoder(label).decode(bytes), encoding });
  let out: { text: string; encoding: Encoding };
  if (bytes[0] === 0xff && bytes[1] === 0xfe) out = as("utf-16le", "UTF-16");
  else if (bytes[0] === 0xfe && bytes[1] === 0xff) out = as("utf-16be", "UTF-16");
  else {
    // no mark, but every other byte zero: UTF-16; where the zeros are says which way round
    const head = bytes.subarray(0, 2000);
    let even = 0;
    let odd = 0;
    head.forEach((b, i) => b === 0 && (i % 2 ? odd++ : even++));
    if (even + odd > head.length / 5) out = as(odd >= even ? "utf-16le" : "utf-16be", "UTF-16");
    else {
      try {
        out = { text: new TextDecoder("utf-8", { fatal: true }).decode(bytes), encoding: "UTF-8" };
      } catch {
        out = as("windows-1252", "Windows-1252");
      }
    }
  }
  // a picture or a program is not text, whatever its name
  if (/[\u0000-\u0008\u000e-\u001f]/.test(out.text.slice(0, 20_000))) throw new CsvError("not_text");
  return out;
}

export type Separator = "," | ";" | "\t";
export const SEPARATOR_NAME: Record<string, string> = { ",": "commas", ";": "semicolons", "\t": "tabs" };

/** RFC 4180: quoted fields with "" and line breaks, CRLF or LF. Records with nothing in them are left out. */
export function parseRecords(text: string, sep: string, max = Infinity): { line: number; fields: string[] }[] {
  const out: { line: number; fields: string[] }[] = [];
  let fields: string[] = [];
  let field = "";
  let quoted = false;
  let line = 0;
  const end = () => {
    fields.push(field);
    line++;
    if (fields.some((f) => f.trim() !== "")) out.push({ line, fields });
    fields = [];
    field = "";
  };
  for (let i = 0; i < text.length && out.length < max; i++) {
    const c = text[i]!;
    if (quoted) {
      if (c !== '"') field += c;
      else if (text[i + 1] === '"') {
        field += '"';
        i++;
      } else quoted = false;
    } else if (c === '"' && field === "") quoted = true;
    else if (c === sep) {
      fields.push(field);
      field = "";
    } else if (c === "\n" || c === "\r") {
      if (c === "\r" && text[i + 1] === "\n") i++;
      end();
    } else field += c;
  }
  if (out.length < max) {
    if (quoted) throw new CsvError("open_quote");
    if (field !== "" || fields.length) end();
  }
  return out;
}

/** The separator that gives the same number of fields (more than one) in most of the first rows. */
export function findSeparator(text: string): Separator {
  let best: { sep: Separator; rows: number; fields: number } = { sep: ",", rows: 0, fields: 0 };
  for (const sep of [",", ";", "\t"] as const) {
    let rows: { fields: string[] }[];
    try {
      rows = parseRecords(text, sep, 11);
    } catch {
      continue;
    }
    const counts = new Map<number, number>();
    for (const r of rows) if (r.fields.length > 1) counts.set(r.fields.length, (counts.get(r.fields.length) ?? 0) + 1);
    for (const [fields, n] of counts) if (n > best.rows || (n === best.rows && fields > best.fields)) best = { sep, rows: n, fields };
  }
  return best.sep;
}

export interface Table {
  encoding: Encoding;
  separator: Separator;
  /** the names of the columns as the file has them; "Column 1" and so on when it has none */
  headers: string[];
  rows: { line: number; fields: string[] }[];
}

export interface Columns {
  email: number | null;
  login: number | null;
  name: number | null;
  first: number | null;
  last: number | null;
  type: number | null;
  memberType: number | null;
  /** "False" means disabled */
  enabled: number | null;
  /** "True" means disabled */
  blocked: number[];
}

const NAMES = {
  email: ["mail", "email", "emailaddress", "primarysmtpaddress", "primaryemail"],
  login: ["userprincipalname", "upn", "username", "signinname"],
  name: ["displayname", "name", "fullname"],
  first: ["firstname", "givenname"],
  last: ["lastname", "surname", "familyname"],
  type: ["usertype"],
  memberType: ["membertype"],
  enabled: ["accountenabled"],
  blocked: ["blockcredential", "blocksignin", "isdeleted"],
};

/** Lower case without spaces, "_", "-" and quotes; the text in square brackets wins ("User name [userPrincipalName] Required"). */
export function columnKey(header: string): string {
  const inner = /\[([^\]]*)\]/.exec(header)?.[1] ?? header;
  return inner.toLowerCase().replace(/[\s_\-"']+/g, "");
}

/** The columns that are certain, and whether a person has to say which holds the addresses (never a silent guess). */
export function findColumns(headers: string[]): { columns: Columns; ask: boolean } {
  const keys = headers.map(columnKey);
  const all = (names: string[]) => keys.flatMap((k, i) => (names.includes(k) ? [i] : []));
  // the order of the names decides between two different ones ("mail" before "email"); the same name twice is unclear
  const one = (names: string[]) => keys.indexOf(names.find((n) => keys.includes(n)) ?? "\0");
  const at = (names: string[]) => {
    const i = one(names);
    return i < 0 ? null : i;
  };
  const columns: Columns = {
    email: at(NAMES.email),
    login: at(NAMES.login),
    name: at(NAMES.name),
    first: at(NAMES.first),
    last: at(NAMES.last),
    type: at(NAMES.type),
    memberType: at(NAMES.memberType),
    enabled: at(NAMES.enabled),
    blocked: all(NAMES.blocked),
  };
  const emails = all(NAMES.email);
  const ask = (columns.email === null && columns.login === null) || emails.length > 1;
  if (emails.length > 1) columns.email = null;
  return { columns, ask };
}

const EMAIL_RE = /^[a-z0-9.!#$%&'*+/=?^_`{|}~-]{1,64}@[a-z0-9-]+(\.[a-z0-9-]+)*$/;
/** The address in the form the server keeps it, or null. The server's own rule (normalizeEmail). */
export function cleanAddress(s: string): string | null {
  const t = s.trim().toLowerCase();
  return t.length <= 254 && EMAIL_RE.test(t) ? t : null;
}

export function readTable(bytes: Uint8Array): Table {
  const { text: whole, encoding } = decode(bytes);
  let text = whole.replace(/^\uFEFF/, "");
  let separator: Separator | null = null;
  const sep = /^"?sep=([,;\t])"?[ \t]*(\r\n|\n|\r)/i.exec(text);
  if (sep) {
    separator = sep[1] as Separator;
    text = text.slice(sep[0].length);
  }
  separator ??= findSeparator(text);
  const records = parseRecords(text, separator);
  // Microsoft's templates begin with a row "version:v1.0"
  if (records[0]?.fields[0]?.trim().toLowerCase().startsWith("version:")) records.shift();
  if (records.length === 0) throw new CsvError("empty");
  const first = records[0]!.fields;
  const known = Object.values(NAMES).flat();
  // a plain list of addresses has no row of names
  const headerless = !first.some((f) => known.includes(columnKey(f))) && first.some((f) => cleanAddress(f) !== null);
  const rows = headerless ? records : records.slice(1);
  if (rows.length === 0) throw new CsvError("empty");
  if (rows.length > MAX_ROWS) throw new CsvError("too_many_rows");
  const width = Math.max(...records.slice(0, 50).map((r) => r.fields.length));
  const headers = headerless ? Array.from({ length: width }, (_, i) => `Column ${i + 1}`) : first.map((h, i) => h.trim() || `Column ${i + 1}`);
  return { encoding, separator, headers, rows };
}

/** Which of two different addresses to use (Access compares with the one the login service sends). */
export type Use = "mail" | "login" | "both";

export interface Entry {
  /** the row in the file as a spreadsheet numbers it */
  line: number;
  name: string;
  email: string | null;
  alias: string | null;
  guest: boolean;
  disabled: boolean;
  /** membertype says it is something else than a person */
  notPerson: boolean;
  /** the address was worked out from a guest's login name */
  check: boolean;
  /** an earlier row has the address */
  twice: boolean;
  /** what to show for a row without an address */
  label: string;
}

const NAME_MAX = 64;
const tidy = (s: string) => s.replace(/[\u0000-\u001f\u007f-\u009f\u202a-\u202e\u2066-\u2069\s]+/g, " ").trim();

/** An invited guest's login name is "ola_example.com#EXT#@tenant...": the last "_" before #EXT# was the "@". */
export function guestAddress(login: string): string | null {
  const before = /^(.*)#ext#/i.exec(login.trim())?.[1];
  const at = before?.lastIndexOf("_") ?? -1;
  return before && at > 0 ? cleanAddress(before.slice(0, at) + "@" + before.slice(at + 1)) : null;
}

export function readPeople(table: Table, c: Columns, use: Use): { entries: Entry[]; differing: number; guestColumn: boolean } {
  const seen = new Set<string>();
  let differing = 0;
  const entries = table.rows.map(({ line, fields }) => {
    const get = (i: number | null) => (i === null ? "" : (fields[i] ?? "").trim());
    const flag = (i: number | null) => get(i).toLowerCase();
    const mail = cleanAddress(get(c.email));
    const rawLogin = get(c.login);
    const ext = /#ext#/i.test(rawLogin);
    const login = ext ? null : cleanAddress(rawLogin);
    const guest = ext || flag(c.type) === "guest";
    let email: string | null;
    let alias: string | null = null;
    let check = false;
    if (ext && !mail) {
      // never the #EXT# name itself
      email = guestAddress(rawLogin);
      check = email !== null;
    } else if (mail && login && mail !== login) {
      differing++;
      if (use === "both") [email, alias] = [mail, login];
      else email = use === "login" ? login : mail;
    } else email = mail ?? login;
    const name = tidy(get(c.name) || [get(c.first), get(c.last)].filter(Boolean).join(" "));
    const twice = email !== null && (seen.has(email) || (alias !== null && seen.has(alias)));
    if (email && !twice) seen.add(email);
    if (alias && !twice) seen.add(alias);
    return {
      line,
      name: [...name].slice(0, NAME_MAX).join(""),
      email,
      alias,
      guest,
      disabled: ["false", "no", "0"].includes(flag(c.enabled)) || c.blocked.some((i) => ["true", "yes", "1"].includes(flag(i))),
      notPerson: c.memberType !== null && flag(c.memberType) !== "" && flag(c.memberType) !== "user",
      check,
      twice,
      label: [...tidy(name || fields.find((f) => f.trim() !== "") || "")].slice(0, 80).join(""),
    };
  });
  return { entries, differing, guestColumn: c.type !== null };
}

export type Status = "new" | "account" | "signup_pending" | "signup_denied" | "invited" | "invalid";

export type GroupId = "invite" | "guests" | "account" | "asked" | "invited" | "disabled" | "notperson" | "twice" | "noaddress";

export interface Group {
  id: GroupId;
  /** the words after the number */
  label: string;
  note?: string;
  /** null: its rows cannot be invited; else whether they are ticked to start with */
  ticked: boolean | null;
}

export const GROUPS: Group[] = [
  { id: "invite", label: "can be invited", ticked: true },
  { id: "asked", label: "have asked for access", note: "inviting them approves the request", ticked: true },
  { id: "guests", label: "guests", note: "people from outside your organisation: tick to invite", ticked: false },
  { id: "disabled", label: "disabled in Microsoft", note: "left out", ticked: false },
  { id: "notperson", label: "not people", note: "left out", ticked: false },
  { id: "account", label: "already have an account", ticked: null },
  { id: "invited", label: "already invited", ticked: null },
  { id: "twice", label: "twice in the file", note: "used once", ticked: null },
  { id: "noaddress", label: "without a usable address", ticked: null },
];

/** Which group of the preview a row belongs to; `status` is what the server said about its addresses. */
export function groupOf(e: Entry, status: (address: string) => Status | undefined): GroupId {
  if (!e.email) return "noaddress";
  if (e.twice) return "twice";
  const is = [status(e.email), e.alias ? status(e.alias) : undefined];
  if (is.includes("account")) return "account";
  if (is.includes("invited")) return "invited";
  if (e.disabled) return "disabled";
  if (e.notPerson) return "notperson";
  if (e.guest) return "guests";
  return is.includes("signup_pending") ? "asked" : "invite";
}
