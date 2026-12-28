// The audit log as administrators read it: search, filters, paging (DESIGN section 96). Lines are written with
// auditStmt (util.ts); the actions and their names are in auditActions.ts.
import { ACTIONS, AREAS, describeAction } from "./auditActions";
import { MAX_QUERY, foldSql, foldText, parsePage, searchWords } from "./paging";
import { ULID_RE, bad, json, parseUlid, ulid } from "./util";

type Row = { id: string; at: number; actor_email: string; action: string; target: string | null; detail: string | null };

/** The total is counted this far; beyond it the answer says total_more. */
export const COUNT_LIMIT = 10_000;
// the page sends every chosen action, so this has to hold all of them
const MAX_ACTIONS = 200;
// a line's id and its `at` are taken from the clock one after the other; this is far more than that can differ
const ID_SLACK_MS = 5_000;
const MAX_MS = 2 ** 48 - 1;

export function auditActions(): Response {
  return json({
    areas: Object.entries(AREAS).map(([id, label]) => ({ id, label })),
    actions: Object.entries(ACTIONS).map(([action, d]) => ({ action, ...d })),
  });
}

function parseTime(url: URL, name: string): number | null {
  const v = url.searchParams.get(name);
  if (v === null || v === "") return null;
  if (!/^\d{1,15}$/.test(v) || Number(v) > MAX_MS) bad("invalid_time");
  return Number(v);
}

/** The lowest id a line written at `ms` can have. */
const idFloor = (ms: number): string => ulid(Math.min(Math.max(ms, 0), MAX_MS)).slice(0, 10) + "0".repeat(16);

/**
 * What a person's lines name: the accounts in `accounts` (an SQL query giving ids), their addresses, computers,
 * profiles and keys, and the accounts that were merged into them.
 */
function aboutAccounts(accounts: string): string {
  const of = (select: string) => `target IN (${select} IN (${accounts}))`;
  return [
    `target IN (${accounts})`,
    of("SELECT email FROM identities WHERE account_id"),
    of("SELECT id FROM devices WHERE account_id"),
    of("SELECT id FROM profiles WHERE account_id"),
    of("SELECT id FROM removed_profiles WHERE account_id"),
    of("SELECT key_id FROM account_keys WHERE account_id"),
    of("SELECT json_extract(detail, '$.source') FROM audit_log WHERE action = 'account.merge' AND target"),
    `actor_email IN (SELECT email FROM identities WHERE account_id IN (${accounts}))`,
    `actor_email IN (SELECT 'device:' || email FROM identities WHERE account_id IN (${accounts}))`,
    `actor_email IN (SELECT 'device:' || id FROM devices WHERE account_id IN (${accounts}))`,
    // computers whose rows are gone (design section 117)
    of("SELECT j.value FROM accounts a, json_each(a.former_computers) j WHERE a.id"),
    `actor_email IN (SELECT 'device:' || j.value FROM accounts a, json_each(a.former_computers) j WHERE a.id IN (${accounts}))`,
  ].join(" OR ");
}

/**
 * `column` holds `p` somewhere. Not `instr` on every line: the different values are read one after the other from the
 * column's index (there are a few thousand, however long the log), and the lines of those that match are then looked up.
 */
const containing = (column: "actor_email" | "target", p: string): string =>
  `${column} IN (WITH RECURSIVE d(v) AS (
     SELECT MIN(${column}) FROM audit_log
     UNION ALL SELECT (SELECT MIN(${column}) FROM audit_log WHERE ${column} > d.v) FROM d WHERE d.v IS NOT NULL
   ) SELECT v FROM d WHERE instr(${foldSql("v")}, ${p}) > 0)`;

interface Filter {
  where: string[];
  binds: unknown[];
}

function filterOf(url: URL, q: string | null): Filter {
  const where: string[] = [];
  const binds: unknown[] = [];
  const bind = (v: unknown) => `?${binds.push(v)}`;

  const from = parseTime(url, "from");
  const to = parseTime(url, "to");
  // ids are in time order, so the range is read from the primary key; `at` decides exactly
  if (from !== null) where.push(`id >= ${bind(idFloor(from - ID_SLACK_MS))}`, `at >= ${bind(from)}`);
  if (to !== null) where.push(`id < ${bind(idFloor(to + ID_SLACK_MS))}`, `at <= ${bind(to)}`);

  const actions = [...new Set((url.searchParams.get("action") ?? "").split(",").filter((a) => a !== ""))];
  if (actions.length > MAX_ACTIONS || actions.some((a) => !/^[A-Za-z0-9_.-]{1,64}$/.test(a))) bad("invalid_action");
  if (actions.length === 1) where.push(`action = ${bind(actions[0])}`);
  else if (actions.length > 1) where.push(`action IN (SELECT value FROM json_each(${bind(JSON.stringify(actions))}))`);

  const account = url.searchParams.get("account");
  if (account) where.push(`(${aboutAccounts(`SELECT ${bind(parseUlid(account, "invalid_account"))}`)})`);

  const person = (url.searchParams.get("person") ?? "").trim();
  if (person.length > MAX_QUERY) bad("invalid_person");
  if (person) {
    const p = bind(foldText(person));
    // by the name too: what was done to somebody names their account, computer or profile, never them
    const found = `SELECT account_id FROM identities WHERE instr(${foldSql("email")}, ${p}) > 0
                    UNION SELECT id FROM accounts WHERE instr(${foldSql("name")}, ${p}) > 0`;
    where.push(`(${containing("actor_email", p)} OR ${containing("target", p)} OR ${aboutAccounts(found)})`);
  }

  for (const word of searchWords(q)) {
    const w = bind(word);
    // the four columns as one text, so it is folded once per line; a word has no line break, so none matches across two
    const any = [`instr(${foldSql("action || char(10) || actor_email || char(10) || coalesce(target, '') || char(10) || coalesce(detail, '')")}, ${w}) > 0`];
    // also by the name people read: "removed" finds "Computer removed" (device.revoke)
    const named = Object.entries(ACTIONS).filter(([, d]) => foldText(d.label).includes(word)).map(([a]) => a);
    if (named.length > 0) any.push(`action IN (SELECT value FROM json_each(${bind(JSON.stringify(named))}))`);
    where.push(`(${any.join(" OR ")})`);
  }
  return { where, binds };
}

const whereSql = (w: string[]): string => (w.length ? `WHERE ${w.join(" AND ")}` : "");

/** The statement of one page; `before` is the last id of the page before. */
export function auditQuery(url: URL): { page: string; pageBinds: unknown[]; count: string; countBinds: unknown[]; limit: number } {
  const page = parsePage(url, { max: 200, dflt: 50 });
  const f = filterOf(url, page.q);
  const before = url.searchParams.get("before");
  const beforeId = before ? parseUlid(before, "invalid_before") : null;
  const n = f.binds.length;
  const where = beforeId ? [...f.where, `id < ?${n + 1}`] : f.where;
  const pageBinds = [...f.binds, ...(beforeId ? [beforeId] : []), page.limit + 1];
  return {
    page: `SELECT id, at, actor_email, action, target, detail FROM audit_log ${whereSql(where)} ORDER BY id DESC LIMIT ?${pageBinds.length}`,
    pageBinds,
    count: `SELECT COUNT(*) AS n FROM (SELECT 1 FROM audit_log ${whereSql(f.where)} LIMIT ${COUNT_LIMIT + 1})`,
    countBinds: f.binds,
    limit: page.limit,
  };
}

export async function auditPage(env: Env, url: URL): Promise<Response> {
  const s = auditQuery(url);
  const found = (await env.DB.prepare(s.page).bind(...s.pageBinds).all<Row>()).results;
  const shown = found.slice(0, s.limit);
  // a first page with everything on it needs no count: a rare search reads the log once, not twice
  const n =
    !url.searchParams.get("before") && found.length <= s.limit
      ? found.length
      : ((await env.DB.prepare(s.count).bind(...s.countBinds).first<{ n: number }>())?.n ?? 0);
  const names = await namesOf(env, shown);
  return json({
    entries: shown.map((r) => ({
      ...r,
      detail: r.detail ? safeParse(r.detail) : null,
      label: describeAction(r.action).label,
      ...names(r),
    })),
    next_before: found.length > s.limit ? shown[shown.length - 1]!.id : null,
    total: Math.min(n, COUNT_LIMIT),
    total_more: n > COUNT_LIMIT,
  });
}

type Named = { name: string; account_id: string | null; account_name: string | null };

/**
 * The names behind the ids of a page, for what still exists. target_name: the account, computer, profile or backup
 * group; target_account_id and target_account_name: whose it is; actor_name: the computer of a `device:<id>` actor.
 */
async function namesOf(env: Env, rows: Row[]) {
  const ids = new Set<string>();
  const emails = new Set<string>();
  for (const r of rows) {
    if (r.target && ULID_RE.test(r.target)) ids.add(r.target);
    else if (r.target?.includes("@")) emails.add(r.target);
    if (r.actor_email.startsWith("device:")) ids.add(r.actor_email.slice(7));
  }
  const byId = new Map<string, Named>();
  const byEmail = new Map<string, Named>();
  if (ids.size > 0 || emails.size > 0) {
    const idList = JSON.stringify([...ids].filter((i) => ULID_RE.test(i)));
    const owned = (table: string) =>
      env.DB.prepare(
        `SELECT t.id AS key, t.name AS name, a.id AS account_id, a.name AS account_name FROM ${table} t
           LEFT JOIN accounts a ON a.id = t.account_id WHERE t.id IN (SELECT value FROM json_each(?1))`,
      ).bind(idList);
    const res = await env.DB.batch<Named & { key: string }>([
      env.DB.prepare("SELECT id AS key, name, id AS account_id, name AS account_name FROM accounts WHERE id IN (SELECT value FROM json_each(?1))").bind(idList),
      owned("devices"),
      owned("profiles"),
      env.DB.prepare("SELECT id AS key, name, NULL AS account_id, NULL AS account_name FROM backup_groups WHERE id IN (SELECT value FROM json_each(?1))").bind(idList),
      env.DB.prepare(
        `SELECT i.email AS key, a.name AS name, a.id AS account_id, a.name AS account_name FROM identities i
           JOIN accounts a ON a.id = i.account_id WHERE i.email IN (SELECT value FROM json_each(?1))`,
      ).bind(JSON.stringify([...emails])),
    ]);
    res.forEach((r, i) => {
      for (const { key, ...v } of r.results) (i === 4 ? byEmail : byId).set(key, v);
    });
  }
  return (r: Row) => {
    const t = r.target ? (byId.get(r.target) ?? byEmail.get(r.target)) : undefined;
    return {
      // a computer whose row is gone
      target_name: t?.name ?? (r.action.startsWith("device.") && r.target && ULID_RE.test(r.target) ? "a removed computer" : null),
      target_account_id: t?.account_id ?? null,
      target_account_name: t?.account_name ?? null,
      actor_name: r.actor_email.startsWith("device:") ? (byId.get(r.actor_email.slice(7))?.name ?? null) : null,
    };
  };
}

function safeParse(s: string): unknown {
  try {
    return JSON.parse(s);
  } catch {
    return null;
  }
}
