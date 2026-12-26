// Backup groups and every change of what is kept (DESIGN section 97). The website and the CLI call the same functions.
//
// Every change goes one way: read the settings, work out the settings as they would be (retentionSettings.apply), and
// write the difference. A change that deletes more is refused until it is asked for with accept_deletions, holds the
// pruning of the accounts it touches for a day, and is kept for that day so that it can be taken back.
import type { AuditAction } from "./auditActions";
import { loadData, planOne, planned } from "./prune";
import { cursorValues, foldSql, pageOf, parsePage, searchWords } from "./paging";
import { RULE_KEYS, type Rules } from "./retention";
import { loadSettings, parseDefault, parseLimit, parseOverrides, parseSettings, settingsStmts, type Loaded } from "./retentionConfig";
import { apply, compare, diff, limitFor, revert, rulesFor, unreadable, type Change, type Comparison, type Entry, type Settings } from "./retentionSettings";
import { HttpError, auditStmt, bad, guard, guardedBatch, json, parseUlid, readJson, ulid, validName } from "./util";

/** How long a change that deletes more waits, and can be taken back. */
export const HOLD_MS = 24 * 3600 * 1000;
/** Up to this many accounts a change that lowers no number is checked against the stored versions before it is saved. */
export const CHECK_ACCOUNTS = 100;
const MAX_GROUPS = 200;
const MAX_MEMBER_IDS = 200;
const PREVIEW_ACCOUNTS = 5;

/** Pruning of these accounts waits until `until` (never shortens a wait). */
export function holdStmt(env: Env, accountIds: string[], until: number): D1PreparedStatement {
  return env.DB.prepare(
    "UPDATE accounts SET prune_hold_until = MAX(COALESCE(prune_hold_until, 0), ?2) WHERE id IN (SELECT value FROM json_each(?1))",
  ).bind(JSON.stringify(accountIds), until);
}

// ---- writing ----

const REV_SQL = "COALESCE((SELECT value FROM server_settings WHERE key = 'backup_rev'), '0')";

/** The settings of every account and the number of the last change, read together. */
async function loadForChange(env: Env): Promise<Loaded & { rev: string }> {
  const res = await env.DB.batch([env.DB.prepare(`SELECT ${REV_SQL} AS rev`), ...settingsStmts(env, null)]);
  return { ...parseSettings(res.slice(1)), rev: (res[0]!.results[0] as { rev: string }).rev };
}

/** One pair (id, v) per entry of a kind, for json_each. */
const pairs = <K extends Entry["k"]>(entries: Entry[], k: K) => entries.filter((e): e is Extract<Entry, { k: K }> => e.k === k);
const J = (col: string) => `json_extract(j.value, '$.${col}')`;

/** The statements that store a difference. Their number does not grow with the number of accounts. */
function writeStmts(env: Env, entries: Entry[], now: number, actor: string): D1PreparedStatement[] {
  const out: D1PreparedStatement[] = [];
  const cols = RULE_KEYS.join(", ");
  for (const e of pairs(entries, "default")) {
    const d = e.after;
    if (!d) out.push(env.DB.prepare("DELETE FROM retention_settings WHERE id = 1"));
    else
      out.push(
        env.DB.prepare(
          `INSERT OR REPLACE INTO retention_settings (id, ${cols}, storage_limit_bytes, updated_at, updated_by)
           VALUES (1, ?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9)`,
        ).bind(...RULE_KEYS.map((k) => d.rules[k]), d.limit, now, actor),
      );
  }
  for (const e of pairs(entries, "group")) {
    const g = e.after;
    if (!g) out.push(env.DB.prepare("DELETE FROM backup_groups WHERE id = ?1").bind(e.id));
    else if (!e.before)
      out.push(
        env.DB.prepare(
          `INSERT INTO backup_groups (id, name, ${cols}, storage_limit_bytes, created_at, updated_at, updated_by)
           VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12)`,
        ).bind(e.id, g.name, ...RULE_KEYS.map((k) => g.rules[k]), g.limit, now, g.updated_at, actor),
      );
    else
      out.push(
        env.DB.prepare(
          `UPDATE backup_groups SET name = ?2, ${RULE_KEYS.map((k, i) => `${k} = ?${i + 3}`).join(", ")}, storage_limit_bytes = ?9, updated_at = ?10, updated_by = ?11 WHERE id = ?1`,
        ).bind(e.id, g.name, ...RULE_KEYS.map((k) => g.rules[k]), g.limit, g.updated_at, actor),
      );
  }
  const column = (k: "account_group" | "account_quota", col: string) => {
    const list = pairs(entries, k).map((e) => ({ id: e.id, v: e.after }));
    if (!list.length) return;
    out.push(
      env.DB.prepare(
        `UPDATE accounts SET ${col} = (SELECT ${J("v")} FROM json_each(?1) j WHERE ${J("id")} = accounts.id)
          WHERE id IN (SELECT ${J("id")} FROM json_each(?1) j)`,
      ).bind(JSON.stringify(list)),
    );
  };
  column("account_group", "backup_group_id");
  column("account_quota", "quota_bytes");
  const own = pairs(entries, "account_own").map((e) => ({ id: e.id, v: e.after }));
  if (own.length) {
    const list = JSON.stringify(own);
    out.push(env.DB.prepare(`DELETE FROM account_retention WHERE account_id IN (SELECT ${J("id")} FROM json_each(?1) j)`).bind(list));
    out.push(
      env.DB.prepare(
        `INSERT INTO account_retention (account_id, ${cols}, updated_at, updated_by)
         SELECT ${J("id")}, ${RULE_KEYS.map((k) => J(`v.${k}`)).join(", ")}, ?2, ?3 FROM json_each(?1) j WHERE ${J("v")} IS NOT NULL`,
      ).bind(list, now, actor),
    );
  }
  const profiles = pairs(entries, "profile").map((e) => ({ id: e.id, v: e.after }));
  if (profiles.length) {
    const list = JSON.stringify(profiles);
    out.push(env.DB.prepare(`DELETE FROM backup_group_profiles WHERE profile_id IN (SELECT ${J("id")} FROM json_each(?1) j)`).bind(list));
    // a profile removed meanwhile gets no row
    out.push(
      env.DB.prepare(
        `INSERT INTO backup_group_profiles (profile_id, group_id)
         SELECT ${J("id")}, ${J("v")} FROM json_each(?1) j WHERE ${J("v")} IS NOT NULL AND EXISTS (SELECT 1 FROM profiles p WHERE p.id = ${J("id")})`,
      ).bind(list),
    );
  }
  return out;
}

const bumpStmt = (env: Env, rev: string, now: number) =>
  env.DB.prepare(
    `INSERT INTO server_settings (key, value, updated_at) VALUES ('backup_rev', ?1, ?2)
     ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
  ).bind(String((Number(rev) || 0) + 1), now);

async function writeBatch(env: Env, rev: string, stmts: D1PreparedStatement[]): Promise<void> {
  try {
    await guardedBatch(env, [guard(env, `${REV_SQL} = ?1`, rev), bumpStmt(env, rev, Date.now()), ...stmts]);
  } catch (e) {
    if (e instanceof HttpError && e.code === "conflict_retry") throw new HttpError(409, "changed_meanwhile");
    throw e;
  }
}

/** Why a change needs accept_deletions; null when it deletes nothing that would be kept now. */
async function deletesMore(env: Env, l: Loaded, after: Settings, cmp: Comparison): Promise<"lower" | "versions" | "unchecked" | null> {
  if (cmp.shrinks) return "lower";
  // No number got smaller. Rules are still not one-way: a larger weekly rule can keep another version of a month than
  // before (ISO weeks cross months). So the stored versions are asked.
  const ids = cmp.orphans ? [...cmp.affected, ""] : cmp.affected;
  if (ids.length > CHECK_ACCOUNTS) return "unchecked";
  for (const id of ids) if ((await countAccount(env, l, after, id)).new_versions > 0) return "versions";
  return null;
}

/**
 * What the nightly run would delete for one account once `after` is saved (`versions`, `bytes`), and how much of that it
 * would keep as things are (`new_*`): the numbers a person is asked about.
 */
async function countAccount(env: Env, l: Loaded, after: Settings, id: string) {
  const data = await loadData(env, id);
  const frozen = l.meta.get(id)?.frozen ?? false;
  const before = planOne(data, l.settings, id, frozen);
  const now = new Set(planned(before));
  const then = planOne(data, after, id, frozen);
  const ids = planned(then);
  const added = ids.filter((x) => !now.has(x));
  const profileOf = new Map(data.snaps.map((s) => [s.id, s.profile_id]));
  const freed = then.usedBytes - then.projectedBytes;
  return {
    versions: ids.length,
    new_versions: added.length,
    bytes: freed,
    new_profiles: new Set(added.map((x) => profileOf.get(x)!)).size,
    new_bytes: Math.max(0, freed - (before.usedBytes - before.projectedBytes)),
  };
}

export interface SaveOptions {
  /** refuse with 409 would_delete unless `accepted` (false only for pages from before 0.13, which cannot ask) */
  ask: boolean;
  accepted: boolean;
  action: AuditAction;
  target: string;
  /** shown in the list of changes that can be taken back */
  name: string;
  detail?: Record<string, unknown>;
}

export interface Saved {
  affected: number;
  /** when the pruning of the affected accounts starts again; null when nothing waits */
  hold_until: number | null;
  change_id: string | null;
}

/** Save one change. `build` checks the request against the settings as they are and says what to change. */
export async function saveChange(env: Env, actor: string, build: (l: Loaded) => Change | Promise<Change>, o: SaveOptions): Promise<Saved> {
  const l = await loadForChange(env);
  const after = apply(l.settings, await build(l));
  const cmp = compare(l.settings, after);
  const why = await deletesMore(env, l, after, cmp);
  if (why && o.ask && !o.accepted) throw new HttpError(409, "would_delete", { accounts: cmp.affected.length, reason: why });
  const now = Date.now();
  const entries = diff(l.settings, after);
  const stmts = writeStmts(env, entries, now, actor);
  let until: number | null = null;
  let changeId: string | null = null;
  if (why) {
    until = now + HOLD_MS;
    changeId = ulid(now);
    stmts.push(holdStmt(env, cmp.affected, until));
    if (cmp.orphans)
      stmts.push(
        env.DB.prepare("INSERT OR REPLACE INTO server_settings (key, value, updated_at) VALUES ('prune_hold_orphans', ?1, ?2)").bind(String(until), now),
      );
    stmts.push(
      env.DB.prepare("INSERT INTO backup_changes (id, at, actor, action, name, accounts, entries, until) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8)").bind(
        changeId,
        now,
        actor,
        o.action,
        o.name,
        cmp.affected.length,
        JSON.stringify(entries),
        until,
      ),
    );
  }
  stmts.push(auditStmt(env, actor, o.action, o.target, { ...o.detail, accounts: cmp.affected.length, deletes_more: why !== null }));
  await writeBatch(env, l.rev, stmts);
  return { affected: cmp.affected.length, hold_until: until, change_id: changeId };
}

/** GET .../backup/changes: the changes that can still be taken back. */
export async function listChanges(env: Env): Promise<Response> {
  const { results } = await env.DB.prepare(
    "SELECT id, at, actor, action, name, accounts, until FROM backup_changes WHERE until > ?1 AND cancelled_at IS NULL ORDER BY at DESC, id DESC LIMIT 100",
  )
    .bind(Date.now())
    .all();
  return json({ changes: results });
}

/** POST .../backup/changes/:id/cancel: put back what was there before, within the day. */
export async function cancelChange(env: Env, actor: string, rawId: string): Promise<Response> {
  const id = parseUlid(rawId);
  const l = await loadForChange(env);
  const row = await env.DB.prepare("SELECT action, name, entries, until, cancelled_at FROM backup_changes WHERE id = ?1")
    .bind(id)
    .first<{ action: string; name: string; entries: string; until: number; cancelled_at: number | null }>();
  if (!row) throw new HttpError(404, "change_not_found");
  if (row.cancelled_at !== null) throw new HttpError(409, "already_cancelled");
  if (row.until <= Date.now()) throw new HttpError(409, "too_late");
  const entries = JSON.parse(row.entries) as Entry[];
  const { results } = await env.DB.prepare("SELECT id, account_id FROM profiles WHERE id IN (SELECT value FROM json_each(?1))")
    .bind(JSON.stringify(entries.filter((e) => e.k === "profile").map((e) => e.id)))
    .all<{ id: string; account_id: string | null }>();
  const back = revert(l.settings, entries, new Map(results.map((r) => [r.id, r.account_id ?? ""])));
  // a group this would point at was deleted meanwhile
  const dangling =
    back !== null && [...[...back.accounts.values()].map((a) => a.group), ...[...back.profiles.values()].map((p) => p.group)].some((g) => g !== null && !back.groups.has(g));
  if (back === null || dangling) throw new HttpError(409, "changed_meanwhile");
  // a deleted group comes back under its name, which another one may have by now
  for (const e of entries) if (e.k === "group" && e.before) await nameFree(env, e.before.name, e.id);
  const now = Date.now();
  await writeBatch(env, l.rev, [
    ...writeStmts(env, diff(l.settings, back), now, actor),
    env.DB.prepare("UPDATE backup_changes SET cancelled_at = ?2 WHERE id = ?1").bind(id, now),
    auditStmt(env, actor, "backup.cancel", id, { action: row.action, name: row.name }),
  ]);
  return json({ ok: true });
}

// ---- reading the request ----

type Body = Record<string, unknown>;
const isObj = (v: unknown): v is Body => typeof v === "object" && v !== null && !Array.isArray(v);

function parseGroup(body: Body): { name: string; rules: Rules; limit: number | null } {
  const name = validName(body.name, 60);
  if (!isObj(body.rules)) bad("invalid_rules");
  // the same checks as for the default, which also has all six rules; its limit is checked apart
  const rules = parseDefault({ ...(body.rules as Body), limit_bytes: 2 ** 30 }).rules;
  return { name, rules, limit: parseLimit(body.limit_bytes, true) };
}

function ids(v: unknown): string[] {
  if (v === undefined || v === null) return [];
  if (!Array.isArray(v) || v.length > MAX_MEMBER_IDS) bad("invalid_ids");
  return [...new Set((v as unknown[]).map((x) => parseUlid(x as string)))];
}

const accepted = (body: Body) => body.accept_deletions === true;

function group(s: Settings, id: string) {
  const g = s.groups.get(id);
  if (!g) throw new HttpError(404, "group_not_found");
  return g;
}

function groupChange(s: Settings, id: string, body: Body): Change {
  const g = group(s, id);
  return { kind: "group", id, ...parseGroup(body), updated_at: Math.max(Date.now(), g.updated_at + 1) };
}

function deleteChange(s: Settings, id: string, body: Body): Change {
  group(s, id);
  const accounts = body.accounts ?? "keep_values";
  if (accounts !== "keep_values" && accounts !== "default") bad("invalid_accounts");
  let profiles = "account";
  if (body.profiles !== undefined && body.profiles !== "account") {
    profiles = parseUlid(body.profiles as string);
    if (profiles === id) bad("invalid_profiles");
    group(s, profiles);
  }
  return { kind: "delete_group", id, accounts, profiles };
}

async function membersChange(env: Env, l: Loaded, id: string, body: Body): Promise<Extract<Change, { kind: "members" }>> {
  group(l.settings, id);
  const addA = ids(body.add_accounts);
  const addP = ids(body.add_profiles);
  const remA = ids(body.remove_accounts);
  const remP = ids(body.remove_profiles);
  const total = addA.length + addP.length + remA.length + remP.length;
  if (total === 0 || total > MAX_MEMBER_IDS) bad("invalid_ids");
  if (addA.some((x) => remA.includes(x)) || addP.some((x) => remP.includes(x))) bad("invalid_ids");
  if (body.clear_own !== undefined && typeof body.clear_own !== "boolean") bad("invalid_clear_own");
  for (const a of addA) {
    if (!l.meta.has(a)) throw new HttpError(404, "account_not_found");
  }
  for (const a of remA) if (l.settings.accounts.get(a)?.group !== id) throw new HttpError(404, "not_a_member");
  for (const p of remP) if (l.settings.profiles.get(p)?.group !== id) throw new HttpError(404, "not_a_member");
  const { results } = await env.DB.prepare("SELECT id, account_id FROM profiles WHERE account_id IS NOT NULL AND id IN (SELECT value FROM json_each(?1))")
    .bind(JSON.stringify(addP))
    .all<{ id: string; account_id: string }>();
  if (results.length !== addP.length) throw new HttpError(404, "profile_not_found");
  return {
    kind: "members",
    id,
    add_accounts: addA,
    add_profiles: results.map((r) => ({ id: r.id, account: r.account_id })),
    remove_accounts: remA,
    remove_profiles: remP,
    clear_own: body.clear_own === true,
  };
}

/** A change as the preview gets it: the body of the request that would save it, plus its kind and group. */
async function anyChange(env: Env, l: Loaded, c: Body): Promise<Change> {
  switch (c.kind) {
    case "default":
      return { kind: "retention", def: c.default === undefined ? undefined : parseDefault(c.default), overrides: parseOverrides(c.overrides) };
    case "group":
      // a new group has no members: nothing to count
      return c.id === undefined ? { kind: "retention", overrides: new Map() } : groupChange(l.settings, parseUlid(c.id as string), c);
    case "delete_group":
      return deleteChange(l.settings, parseUlid(c.id as string), c);
    case "members":
      return membersChange(env, l, parseUlid(c.id as string), c);
    default:
      return bad("invalid_change");
  }
}

/**
 * POST .../backup/preview {change, accounts?}: without accounts, which accounts the change touches and whether it lowers
 * a number; with up to five account ids, what the nightly run would delete for each once it is saved. Read only.
 */
export async function preview(req: Request, env: Env): Promise<Response> {
  const body = await readJson(req);
  if (!isObj(body.change)) bad("invalid_change");
  const l = await loadSettings(env, null);
  const after = apply(l.settings, await anyChange(env, l, body.change as Body));
  if (body.accounts === undefined) {
    const cmp = compare(l.settings, after);
    return json({ affected: cmp.affected, tightens: cmp.shrinks, check_limit: CHECK_ACCOUNTS });
  }
  const want = ids(body.accounts);
  if (want.length > PREVIEW_ACCOUNTS) bad("too_many_accounts");
  const out = [];
  for (const id of want) {
    const m = l.meta.get(id);
    if (!m) throw new HttpError(404, "account_not_found");
    out.push({ id, name: m.name, ...(await countAccount(env, l, after, id)) });
  }
  return json({ accounts: out });
}

// ---- groups ----

async function groupJson(env: Env, where: string, binds: unknown[], tail: string) {
  const { results } = await env.DB.prepare(
    `SELECT g.id AS id, g.name AS name, ${RULE_KEYS.map((k) => `g.${k} AS ${k}`).join(", ")}, g.storage_limit_bytes AS limit_bytes, g.updated_at AS version, g.updated_by AS updated_by,
            ${foldSql("g.name")} AS sort_name,
            (SELECT COUNT(*) FROM accounts a WHERE a.backup_group_id = g.id) AS accounts,
            (SELECT COUNT(*) FROM backup_group_profiles m JOIN profiles p ON p.id = m.profile_id AND p.deleted_at IS NULL WHERE m.group_id = g.id) AS profiles
       FROM backup_groups g ${where} ${tail}`,
  )
    .bind(...binds)
    .all<Record<string, unknown>>();
  return results;
}

const publicGroup = ({ sort_name: _s, ...r }: Record<string, unknown>) => ({
  id: r.id as string,
  name: r.name as string,
  rules: Object.fromEntries(RULE_KEYS.map((k) => [k, r[k]])),
  limit_bytes: r.limit_bytes,
  version: r.version,
  updated_by: r.updated_by,
  accounts: r.accounts,
  profiles: r.profiles,
});

export async function listGroups(env: Env, url: URL): Promise<Response> {
  const page = parsePage(url, { max: 200, dflt: 50 });
  const binds: unknown[] = [];
  const cond: string[] = [];
  for (const w of searchWords(page.q)) cond.push(`instr(${foldSql("g.name")}, ?${binds.push(w)}) > 0`);
  const total = await env.DB.prepare(`SELECT COUNT(*) AS n FROM backup_groups g ${cond.length ? "WHERE " + cond.join(" AND ") : ""}`)
    .bind(...binds)
    .first<{ n: number }>();
  if (page.cursor) {
    const [name, id] = cursorValues(page.cursor, ["string", "string"]);
    cond.push(`(${foldSql("g.name")}, g.id) > (?${binds.push(name)}, ?${binds.push(id)})`);
  }
  const rows = await groupJson(env, cond.length ? "WHERE " + cond.join(" AND ") : "", binds, `ORDER BY sort_name, g.id LIMIT ${page.limit + 1}`);
  const p = pageOf(rows, page.limit, (r) => [r.sort_name as string, r.id as string]);
  return json({ groups: p.rows.map(publicGroup), next_cursor: p.next_cursor, total: total?.n ?? 0 });
}

export async function getGroup(env: Env, rawId: string, status = 200): Promise<Response> {
  const [row] = await groupJson(env, "WHERE g.id = ?1", [parseUlid(rawId)], "");
  if (!row) throw new HttpError(404, "group_not_found");
  return json(publicGroup(row), status);
}

async function nameFree(env: Env, name: string, id: string): Promise<void> {
  if (await env.DB.prepare("SELECT 1 AS x FROM backup_groups WHERE name = ?1 COLLATE NOCASE AND id != ?2").bind(name, id).first()) {
    throw new HttpError(409, "name_taken");
  }
}

export async function createGroup(req: Request, env: Env, actor: string): Promise<Response> {
  const g = parseGroup(await readJson(req));
  const id = ulid();
  await nameFree(env, g.name, id);
  await saveChange(
    env,
    actor,
    (l) => {
      if (l.settings.groups.size >= MAX_GROUPS) throw new HttpError(409, "too_many_groups");
      return { kind: "group", id, ...g, updated_at: Date.now() };
    },
    { ask: true, accepted: false, action: "backup.group.create", target: id, name: g.name, detail: { ...g.rules, limit_bytes: g.limit } },
  );
  return getGroup(env, id, 201);
}

export async function updateGroup(req: Request, env: Env, actor: string, rawId: string): Promise<Response> {
  const id = parseUlid(rawId);
  const body = await readJson(req);
  const g = parseGroup(body);
  await nameFree(env, g.name, id);
  const saved = await saveChange(
    env,
    actor,
    (l) => {
      if (group(l.settings, id).updated_at !== body.version) throw new HttpError(409, "changed_meanwhile");
      return groupChange(l.settings, id, body);
    },
    { ask: true, accepted: accepted(body), action: "backup.group.update", target: id, name: g.name, detail: { ...g.rules, limit_bytes: g.limit } },
  );
  const [row] = await groupJson(env, "WHERE g.id = ?1", [id], "");
  return json({ ...publicGroup(row!), ...saved });
}

export async function deleteGroup(req: Request, env: Env, actor: string, rawId: string): Promise<Response> {
  const id = parseUlid(rawId);
  const body = await readJson(req);
  const name = (await env.DB.prepare("SELECT name FROM backup_groups WHERE id = ?1").bind(id).first<{ name: string }>())?.name ?? "";
  const saved = await saveChange(env, actor, (l) => deleteChange(l.settings, id, body), {
    ask: true,
    accepted: accepted(body),
    action: "backup.group.delete",
    target: id,
    name,
    detail: { name },
  });
  return json({ ok: true, ...saved });
}

export async function changeMembers(req: Request, env: Env, actor: string, rawId: string): Promise<Response> {
  const id = parseUlid(rawId);
  const body = await readJson(req);
  const name = (await env.DB.prepare("SELECT name FROM backup_groups WHERE id = ?1").bind(id).first<{ name: string }>())?.name ?? "";
  let detail: Record<string, unknown> = {};
  const saved = await saveChange(
    env,
    actor,
    async (l) => {
      const c = await membersChange(env, l, id, body);
      // ids, not names or addresses
      Object.assign(detail, {
        add_accounts: c.add_accounts,
        add_profiles: c.add_profiles.map((p) => p.id),
        remove_accounts: c.remove_accounts,
        remove_profiles: c.remove_profiles,
        clear_own: c.clear_own,
      });
      return c;
    },
    { ask: true, accepted: accepted(body), action: "backup.group.members", target: id, name, detail },
  );
  return json({ ok: true, ...saved });
}

/** Search words over columns: every word in at least one of them; an account's addresses count too. */
function searchCond(q: string | null, cols: string[], account: string, binds: unknown[]): string[] {
  return searchWords(q).map((w) => {
    const n = `?${binds.push(w)}`;
    const email = `EXISTS (SELECT 1 FROM identities i WHERE i.account_id = ${account} AND instr(${foldSql("i.email")}, ${n}) > 0)`;
    return `(${[...cols.map((c) => `instr(${foldSql(c)}, ${n}) > 0`), email].join(" OR ")})`;
  });
}

async function emailsOf(env: Env, accountIds: string[]): Promise<Map<string, string[]>> {
  const { results } = await env.DB.prepare("SELECT account_id, email FROM identities WHERE account_id IN (SELECT value FROM json_each(?1)) ORDER BY email")
    .bind(JSON.stringify(accountIds))
    .all<{ account_id: string; email: string }>();
  const out = new Map<string, string[]>();
  for (const r of results) out.set(r.account_id, [...(out.get(r.account_id) ?? []), r.email]);
  return out;
}

/** One page of a list sorted by (k, id); `from` has the columns, `k` is the folded or numeric sort value. */
async function paged(env: Env, url: URL, select: string, cond: string[], binds: unknown[], o: { desc?: boolean; type: "string" | "number" }) {
  const page = parsePage(url, { max: 200, dflt: 50 });
  const where = cond.length ? "WHERE " + cond.join(" AND ") : "";
  const total = await env.DB.prepare(`SELECT COUNT(*) AS n FROM (${select} ${where})`)
    .bind(...binds)
    .first<{ n: number }>();
  let after = "";
  if (page.cursor) {
    const [k, id] = cursorValues(page.cursor, [o.type, "string"]);
    const a = `?${binds.push(k)}`;
    after = o.desc ? `WHERE (k < ${a} OR (k = ${a} AND id > ?${binds.push(id)}))` : `WHERE (k, id) > (${a}, ?${binds.push(id)})`;
  }
  const { results } = await env.DB.prepare(`SELECT * FROM (${select} ${where}) ${after} ORDER BY k ${o.desc ? "DESC" : ""}, id LIMIT ${page.limit + 1}`)
    .bind(...binds)
    .all<Record<string, unknown>>();
  const p = pageOf(results, page.limit, (r) => [r.k as string | number, r.id as string]);
  return { rows: p.rows, next_cursor: p.next_cursor, total: total?.n ?? 0, q: page.q };
}

/** GET .../backup/groups/:id/members?kind=account|profile */
export async function listMembers(env: Env, url: URL, rawId: string): Promise<Response> {
  const id = parseUlid(rawId);
  if (!(await env.DB.prepare("SELECT 1 AS x FROM backup_groups WHERE id = ?1").bind(id).first())) throw new HttpError(404, "group_not_found");
  const kind = url.searchParams.get("kind") ?? "account";
  const q = parsePage(url, { max: 200, dflt: 50 }).q;
  const binds: unknown[] = [id];
  if (kind === "account") {
    const cond = ["a.backup_group_id = ?1", ...searchCond(q, ["a.name"], "a.id", binds)];
    const r = await paged(
      env,
      url,
      `SELECT a.id AS id, a.name AS name, EXISTS (SELECT 1 FROM account_retention o WHERE o.account_id = a.id) AS own_values, ${foldSql("a.name")} AS k FROM accounts a`,
      cond,
      binds,
      { type: "string" },
    );
    const emails = await emailsOf(env, r.rows.map((x) => x.id as string));
    return json({
      members: r.rows.map((x) => ({ id: x.id, name: x.name, emails: emails.get(x.id as string) ?? [], own_values: !!x.own_values })),
      next_cursor: r.next_cursor,
      total: r.total,
    });
  }
  if (kind !== "profile") bad("invalid_kind");
  const cond = ["m.group_id = ?1", "p.deleted_at IS NULL", ...searchCond(q, ["p.name", "a.name"], "a.id", binds)];
  const r = await paged(
    env,
    url,
    `SELECT p.id AS id, p.name AS name, a.id AS account_id, a.name AS account_name, ${foldSql("p.name")} AS k
       FROM backup_group_profiles m JOIN profiles p ON p.id = m.profile_id JOIN accounts a ON a.id = p.account_id`,
    cond,
    binds,
    { type: "string" },
  );
  return json({
    members: r.rows.map((x) => ({ id: x.id, name: x.name, account: { id: x.account_id, name: x.account_name } })),
    next_cursor: r.next_cursor,
    total: r.total,
  });
}

/** GET .../backup/accounts?q=: accounts to put in a group. */
export async function searchAccounts(env: Env, url: URL): Promise<Response> {
  const binds: unknown[] = [];
  const cond = searchCond(parsePage(url, { max: 200, dflt: 50 }).q, ["a.name"], "a.id", binds);
  const r = await paged(env, url, `SELECT a.id AS id, a.name AS name, a.backup_group_id AS group_id, EXISTS (SELECT 1 FROM account_retention o WHERE o.account_id = a.id) AS own_values, ${foldSql("a.name")} AS k FROM accounts a`, cond, binds, { type: "string" });
  const emails = await emailsOf(env, r.rows.map((x) => x.id as string));
  return json({
    accounts: r.rows.map((x) => ({ id: x.id, name: x.name, emails: emails.get(x.id as string) ?? [], group_id: x.group_id, own_values: !!x.own_values })),
    next_cursor: r.next_cursor,
    total: r.total,
  });
}

// ---- profiles ----

const PROFILE_SELECT = (k: string) =>
  `SELECT p.id AS id, p.name AS name, p.family AS family, a.id AS account_id, a.name AS account_name,
          (SELECT COUNT(*) FROM snapshots s WHERE s.profile_id = p.id) AS versions,
          (SELECT MAX(s.created_at) FROM snapshots s WHERE s.profile_id = p.id) AS last_commit_at, ${k} AS k
     FROM profiles p JOIN accounts a ON a.id = p.account_id LEFT JOIN backup_group_profiles m ON m.profile_id = p.id`;

function profileJson(s: Settings, r: Record<string, unknown>, emails: Map<string, string[]>) {
  const acc = r.account_id as string;
  const res = rulesFor(s, acc, r.id as string);
  const g = res.group_id === null ? undefined : s.groups.get(res.group_id);
  return {
    id: r.id,
    name: r.name,
    family: r.family ?? "gecko",
    account: { id: acc, name: r.account_name, emails: emails.get(acc) ?? [] },
    versions: r.versions,
    last_commit_at: r.last_commit_at,
    source: res.source,
    group: g ? { id: res.group_id, name: g.name } : null,
    /** a setting of this account cannot be read: nothing of it is pruned */
    unreadable: unreadable(s, acc),
  };
}

/** The bytes each profile's versions refer to (a blob counts once per profile). */
async function sizesOf(env: Env, profileIds: string[]): Promise<Map<string, number>> {
  const mine = "SELECT value FROM json_each(?1)";
  const { results } = await env.DB.prepare(
    `SELECT x.profile_id AS id, COALESCE(SUM(b.size), 0) AS n FROM (
       SELECT s.profile_id AS profile_id, e.blob_id AS blob_id FROM snapshots s JOIN snapshot_blobs e ON e.snapshot_id = s.id AND e.dead = 0
        WHERE s.profile_id IN (${mine})
       UNION SELECT profile_id, manifest_blob FROM snapshots WHERE profile_id IN (${mine})
     ) x JOIN blobs b ON b.id = x.blob_id GROUP BY x.profile_id`,
  )
    .bind(JSON.stringify(profileIds))
    .all<{ id: string; n: number }>();
  return new Map(results.map((r) => [r.id, r.n]));
}

export async function listProfiles(env: Env, url: URL): Promise<Response> {
  const sort = url.searchParams.get("sort") ?? "name";
  const keys: Record<string, string> = {
    name: foldSql("p.name"),
    owner: foldSql("a.name"),
    last: "COALESCE((SELECT MAX(s.created_at) FROM snapshots s WHERE s.profile_id = p.id), 0)",
  };
  if (!Object.hasOwn(keys, sort)) bad("invalid_sort");
  const binds: unknown[] = [];
  const cond = ["p.deleted_at IS NULL", ...searchCond(parsePage(url, { max: 200, dflt: 50 }).q, ["p.name", "a.name"], "a.id", binds)];
  const filter = url.searchParams.get("group");
  // a profile's group is its own, else its account's (whose own values then win over it)
  if (filter === "none") cond.push("m.group_id IS NULL AND a.backup_group_id IS NULL");
  else if (filter === "own") cond.push("m.group_id IS NULL AND EXISTS (SELECT 1 FROM account_retention o WHERE o.account_id = a.id)");
  else if (filter) cond.push(`COALESCE(m.group_id, a.backup_group_id) = ?${binds.push(parseUlid(filter))}`);
  const r = await paged(env, url, PROFILE_SELECT(keys[sort]!), cond, binds, { type: sort === "last" ? "number" : "string", desc: sort === "last" });
  const [{ settings }, emails] = await Promise.all([loadSettings(env, null), emailsOf(env, r.rows.map((x) => x.account_id as string))]);
  const sizes = await sizesOf(env, r.rows.map((x) => x.id as string));
  return json({ profiles: r.rows.map((x) => ({ ...profileJson(settings, x, emails), bytes: sizes.get(x.id as string) ?? 0 })), next_cursor: r.next_cursor, total: r.total });
}

export async function getProfile(env: Env, rawId: string): Promise<Response> {
  const id = parseUlid(rawId);
  const row = await env.DB.prepare(`${PROFILE_SELECT("0")} WHERE p.id = ?1 AND p.deleted_at IS NULL`).bind(id).first<Record<string, unknown>>();
  if (!row) throw new HttpError(404, "profile_not_found");
  const acc = row.account_id as string;
  const [{ settings }, emails, size, extra] = await Promise.all([
    loadSettings(env, acc),
    emailsOf(env, [acc]),
    env.DB.prepare(
      `SELECT COALESCE(SUM(size), 0) AS n FROM blobs WHERE id IN (
         SELECT e.blob_id FROM snapshot_blobs e JOIN snapshots s ON s.id = e.snapshot_id WHERE s.profile_id = ?1 AND e.dead = 0
         UNION SELECT manifest_blob FROM snapshots WHERE profile_id = ?1)`,
    )
      .bind(id)
      .first<{ n: number }>(),
    env.DB.prepare("SELECT (SELECT MIN(created_at) FROM snapshots WHERE profile_id = ?1) AS oldest_at, used_bytes, prune_hold_until FROM accounts WHERE id = ?2")
      .bind(id, acc)
      .first<{ oldest_at: number | null; used_bytes: number; prune_hold_until: number | null }>(),
  ]);
  const res = rulesFor(settings, acc, id);
  const limit = limitFor(settings, acc);
  const hold = extra?.prune_hold_until ?? null;
  return json({
    ...profileJson(settings, row, emails),
    rules: res.rules,
    rule_sources: res.rule_sources,
    limit_bytes: limit.limit,
    limit_source: limit.source,
    bytes: size?.n ?? 0,
    oldest_at: extra?.oldest_at ?? null,
    account_used_bytes: extra?.used_bytes ?? 0,
    prune_hold_until: hold !== null && hold > Date.now() ? hold : null,
  });
}
