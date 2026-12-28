// Backup groups and every change of what is kept (DESIGN section 97). The website and the CLI call the same functions.
//
// Every change goes one way: read the settings, work out the settings as they would be (retentionSettings.apply), and
// write the difference. A change that deletes more is refused until it is asked for with accept_deletions and the
// `confirm` of what was shown, waits a day during which the old rules go on (waiting.ts), and can be taken back then.
import { asAdmin } from "./admins";
import type { AuditAction } from "./auditActions";
import { REV_SQL } from "./fold";
import { loadData, planOne, planned, type AccountData } from "./prune";
import { cursorValues, foldSql, pageOf, parsePage, searchWords } from "./paging";
import { RULE_KEYS, type Rules } from "./retention";
import { loadSettings, parseDefault, parseLimit, parseOverrides, parseSettings, settingsStmts, type Loaded } from "./retentionConfig";
import {
  apply,
  compare,
  copiedBy,
  diff,
  limitFor,
  revert,
  rulesFor,
  rulesShrink,
  unreadable,
  type Change,
  type Comparison,
  type Entry,
  type Settings,
} from "./retentionSettings";
import { RULES_VERSION, oldAccount, oldProfile, oldRules, type StoredOld } from "./waiting";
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

/** The settings of every account and the number of the last change, read together. */
export async function loadForChange(env: Env): Promise<Loaded & { rev: string }> {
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

/** Older Workers clean up nothing while this row is there (waiting.ts). A higher number stays. */
const rulesMarkStmt = (env: Env, now: number) =>
  env.DB.prepare(
    `INSERT INTO server_settings (key, value, updated_at) VALUES ('prune_rules', ?1, ?2)
     ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at WHERE server_settings.value IN ('0', '1')`,
  ).bind(String(RULES_VERSION), now);

/** A change that waits: the hold shown on its accounts, the row with the old rules, and the mark for older Workers. */
function waitingStmts(
  env: Env,
  w: { id: string; now: number; actor: string; action: string; name: string; accounts: string[]; entries: Entry[]; old: StoredOld },
): D1PreparedStatement[] {
  const until = w.now + HOLD_MS;
  return [
    holdStmt(env, w.accounts, until),
    env.DB.prepare("INSERT INTO backup_changes (id, at, actor, action, name, accounts, entries, old, until) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9)").bind(
      w.id,
      w.now,
      w.actor,
      w.action,
      w.name,
      w.accounts.length,
      JSON.stringify(w.entries),
      JSON.stringify(w.old),
      until,
    ),
    rulesMarkStmt(env, w.now),
  ];
}

const bumpStmt = (env: Env, rev: string, now: number) =>
  env.DB.prepare(
    `INSERT INTO server_settings (key, value, updated_at) VALUES ('backup_rev', ?1, ?2)
     ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
  ).bind(String((Number(rev) || 0) + 1), now);

/** `actor` is an address, from an administrator's computer with "device:" before it; rights are checked in the batch. */
async function writeBatch(env: Env, actor: string, rev: string, stmts: D1PreparedStatement[]): Promise<void> {
  try {
    await asAdmin(env, { email: actor.replace(/^device:/, "") }, [guard(env, `${REV_SQL} = ?1`, rev), bumpStmt(env, rev, Date.now()), ...stmts]);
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
  const n = await countMore(env, l, after, cmp);
  return n === null ? "unchecked" : n > 0 ? "versions" : null;
}

/** What a change touches. An account that is being deleted is none of its business any more. */
function compared(l: Loaded, after: Settings): Comparison {
  const cmp = compare(l.settings, after);
  return { ...cmp, affected: cmp.affected.filter((id) => !l.meta.get(id)?.deleting) };
}

const concerned = (cmp: Comparison) => (cmp.orphans ? [...cmp.affected, ""] : cmp.affected);

/** How many versions more go once `after` is saved; null: too many accounts to count. */
async function countMore(env: Env, l: Loaded, after: Settings, cmp: Comparison): Promise<number | null> {
  const ids = concerned(cmp);
  if (ids.length > CHECK_ACCOUNTS) return null;
  let n = 0;
  for (const id of ids) n += (await countAccount(env, l, after, id)).new_versions;
  return n;
}

interface Counted {
  versions: number;
  new_versions: number;
  bytes: number;
  new_profiles: number;
  new_bytes: number;
  profiles: { id: string; name: string; new_versions: number; new_bytes: number }[];
}

/** The bytes only these versions of one profile hold: what goes with them. */
function sizeOf(data: AccountData, gone: Set<string>): number {
  const size = new Map<string, number>();
  const kept = new Set<string>();
  const mine = new Set<string>();
  const see = (snapshot: string, blob: string, bytes: number) => {
    if (bytes > 0) size.set(blob, bytes);
    (gone.has(snapshot) ? mine : kept).add(blob);
  };
  for (const s of data.snaps) see(s.id, s.manifest_blob, s.manifest_size);
  for (const e of data.events) if (!e.dead) see(e.snapshot_id, e.blob_id, e.size);
  let n = 0;
  for (const b of mine) if (!kept.has(b)) n += size.get(b) ?? 0;
  return n;
}

/**
 * What the nightly run deletes of one account once `after` is saved and its wait is over, and how much of that it keeps
 * now. An account that is starting over is counted like any other: it is pruned again when that is done.
 */
async function countAccount(env: Env, l: Loaded, after: Settings, id: string): Promise<Counted> {
  if (l.meta.get(id)?.deleting) return { versions: 0, new_versions: 0, bytes: 0, new_profiles: 0, new_bytes: 0, profiles: [] };
  const data = await loadData(env, id);
  const before = planOne(data, l.settings, id, false);
  const now = new Set(planned(before));
  const then = planOne(data, after, id, false);
  const ids = planned(then);
  const added = ids.filter((x) => !now.has(x));
  const profileOf = new Map(data.snaps.map((s) => [s.id, s.profile_id]));
  const freed = then.usedBytes - then.projectedBytes;
  // which profiles lose versions, so that the warning can name them
  const lost = new Map<string, string[]>();
  for (const x of added) {
    const p = profileOf.get(x)!;
    lost.set(p, [...(lost.get(p) ?? []), x]);
  }
  const names = new Map(
    lost.size === 0
      ? []
      : (await env.DB.prepare("SELECT id, name FROM profiles WHERE id IN (SELECT value FROM json_each(?1))").bind(JSON.stringify([...lost.keys()])).all<{ id: string; name: string }>()).results.map((r) => [r.id, r.name]),
  );
  return {
    profiles: [...lost]
      .map(([p, gone]) => ({ id: p, name: names.get(p) ?? "", new_versions: gone.length, new_bytes: sizeOf(data, new Set(gone)) }))
      .sort((a, b) => b.new_versions - a.new_versions),
    versions: ids.length,
    new_versions: added.length,
    bytes: freed,
    new_profiles: lost.size,
    new_bytes: Math.max(0, freed - (before.usedBytes - before.projectedBytes)),
  };
}

/**
 * What a preview or a refusal hands out and `confirm` must bring back: the number of the last change and how many
 * versions more were shown. It holds while nothing was changed and no more would go.
 */
const confirmToken = (rev: string, versions: number | null) => `${rev}.${versions ?? "*"}`;

function confirmed(confirm: unknown, rev: string, versions: number | null): boolean {
  const m = typeof confirm === "string" ? /^(\d{1,15})\.(\d{1,15}|\*)$/.exec(confirm) : null;
  if (!m || m[1] !== rev) return false;
  return versions === null ? m[2] === "*" : m[2] !== "*" && versions <= Number(m[2]);
}

export interface SaveOptions {
  /** refuse with 409 would_delete unless confirmed (false only for pages from before 0.13, which cannot ask) */
  ask: boolean;
  accepted: boolean;
  /** the `confirm` of the preview or of the refusal */
  confirm: unknown;
  action: AuditAction;
  target: string;
  /** shown in the list of changes that can be taken back */
  name: string;
  detail?: Record<string, unknown>;
  /** further statements of the same batch */
  also?: (now: number) => D1PreparedStatement[] | Promise<D1PreparedStatement[]>;
}

export interface Saved {
  affected: number;
  /** until when the rules from before go on; null when nothing waits */
  hold_until: number | null;
  change_id: string | null;
}

/** Refuse a change that deletes more unless what would go now is what was shown. */
export function askFirst(o: { ask: boolean; accepted: boolean; confirm: unknown }, rev: string, why: string, accounts: number, versions: number | null): void {
  if (!o.ask || (o.accepted && confirmed(o.confirm, rev, versions))) return;
  throw new HttpError(409, "would_delete", { accounts, reason: why, versions, confirm: confirmToken(rev, versions) });
}

/**
 * Save one change. `build` checks the request against the settings as they are and says what to change: a change, or the
 * settings as they are to be.
 */
export async function saveChange(
  env: Env,
  actor: string,
  build: (l: Loaded & { rev: string }) => Change | { after: Settings } | Promise<Change | { after: Settings }>,
  o: SaveOptions,
): Promise<Saved> {
  const l = await loadForChange(env);
  const built = await build(l);
  const after = "after" in built ? built.after : apply(l.settings, built);
  const cmp = compared(l, after);
  const why = await deletesMore(env, l, after, cmp);
  if (why && o.ask) askFirst(o, l.rev, why, cmp.affected.length, await countMore(env, l, after, cmp));
  const now = Date.now();
  const entries = diff(l.settings, after);
  const stmts = writeStmts(env, entries, now, actor);
  let until: number | null = null;
  let changeId: string | null = null;
  if (why || cmp.later) {
    until = now + HOLD_MS;
    changeId = ulid(now);
    const old = await oldRules(env, l.settings, after, cmp.affected, cmp.orphans);
    if (o.action === CANCEL) old.d = why !== null;
    stmts.push(...waitingStmts(env, { id: changeId, now, actor, action: o.action, name: o.name, accounts: cmp.affected, entries, old }));
  } else if (after.groups.size > 0) stmts.push(rulesMarkStmt(env, now));
  if (o.also) stmts.push(...(await o.also(now)));
  stmts.push(auditStmt(env, actor, o.action, o.target, { ...o.detail, accounts: cmp.affected.length, deletes_more: why !== null }));
  await writeBatch(env, actor, l.rev, stmts);
  return { affected: cmp.affected.length, hold_until: until, change_id: changeId };
}

/** A merge is a change that cannot be taken back. */
const MERGE = "account.merge";
/** A cancellation is listed while its own wait runs, but never offers to be cancelled: that would delete again. */
const CANCEL = "backup.cancel";

/**
 * The part of a merge (accountsAdmin.mergeAccounts) that concerns what is kept: whether the moved profiles lose more
 * under the target's settings, and the statements that record the wait. The source's profiles keep their old rules for
 * the day; the limit deletes nothing of the merged account meanwhile. `keepGroup`: profiles without a group of their own
 * get the group of the source account.
 */
export async function mergeChange(
  env: Env,
  actor: string,
  target: string,
  source: string,
  keepGroup: boolean,
  o: { ask: boolean; accepted: boolean; confirm: unknown },
): Promise<{ rev: string; stmts: D1PreparedStatement[]; hold_until: number | null; change_id: string | null }> {
  const l = await loadForChange(env);
  const { results } = await env.DB.prepare("SELECT id, account_id FROM profiles WHERE account_id IN (?1, ?2)")
    .bind(target, source)
    .all<{ id: string; account_id: string }>();
  const moved = results.filter((r) => r.account_id === source);
  const group = l.settings.accounts.get(source)?.group ?? null;
  const kept = keepGroup && group !== null && l.settings.groups.has(group) ? moved.filter((p) => !l.settings.profiles.has(p.id)) : [];
  const after: Settings = { ...l.settings, accounts: new Map(l.settings.accounts), profiles: new Map(l.settings.profiles) };
  after.accounts.delete(source);
  for (const [id, p] of after.profiles) if (p.account === source) after.profiles.set(id, { group: p.group, account: target });
  for (const p of kept) after.profiles.set(p.id, { group: group!, account: target });
  const stmts = writeStmts(
    env,
    kept.map((p): Entry => ({ k: "profile", id: p.id, before: null, after: group })),
    Date.now(),
    actor,
  );
  if (moved.length === 0) return { rev: l.rev, stmts, hold_until: null, change_id: null };

  const [s, t] = [await loadData(env, source), await loadData(env, target)];
  const both = { used_bytes: s.used_bytes + t.used_bytes, snaps: [...s.snaps, ...t.snaps], events: [...s.events, ...t.events] };
  const now0 = new Set([...planned(planOne(s, l.settings, source, false)), ...planned(planOne(t, l.settings, target, false))]);
  const versions = planned(planOne(both, after, target, false)).filter((x) => !now0.has(x)).length;
  const eff = (st: Settings, a: string, p: string) => (unreadable(st, a) ? null : rulesFor(st, a, p).rules);
  const lim = (st: Settings, a: string) => (unreadable(st, a) ? Infinity : (limitFor(st, a).limit ?? Infinity));
  const lower =
    lim(after, target) < lim(l.settings, source) ||
    moved.some((p) => {
      const [a, b] = [eff(l.settings, source, p.id), eff(after, target, p.id)];
      return b !== null && (a === null || rulesShrink(a, b));
    });
  const why = lower ? "lower" : versions > 0 ? "versions" : null;
  if (why) askFirst(o, l.rev, why, 1, versions);

  const account = oldAccount(l.settings, target);
  const old: StoredOld = { a: { [target]: account && { ...account, l: null } }, p: {} };
  for (const p of results) old.p[p.id] = oldProfile(l.settings, p.account_id, p.id);
  const names = [source, target].map((id) => l.meta.get(id)?.name ?? "");
  const now = Date.now();
  const id = ulid(now);
  stmts.push(...waitingStmts(env, { id, now, actor, action: MERGE, name: `${names[0]} into ${names[1]}`, accounts: [target], entries: [], old }));
  return { rev: l.rev, stmts, hold_until: now + HOLD_MS, change_id: id };
}

/** The statements that raise the change counter, for a writer that guards its own batch. */
export const changeStmts = (env: Env, rev: string): D1PreparedStatement[] => [guard(env, `${REV_SQL} = ?1`, rev), bumpStmt(env, rev, Date.now())];

/** What a stored change touched, for the pages: whose it is, and how many were put in or taken out. */
function touched(json: string) {
  const out = { groups: new Set<string>(), account_id: null as string | null, added_accounts: 0, removed_accounts: 0, added_profiles: 0, removed_profiles: 0 };
  let entries: Entry[] = [];
  try {
    const v: unknown = JSON.parse(json);
    if (Array.isArray(v)) entries = v as Entry[];
  } catch {
    // listed all the same, only without these words
  }
  for (const e of entries) {
    if (e.k === "group") out.groups.add(e.id);
    else if (e.k === "account_group" || e.k === "profile") {
      for (const g of [e.before, e.after]) if (g) out.groups.add(g);
      const n = e.k === "profile" ? "profiles" : "accounts";
      if (e.after) out[`added_${n}`]++;
      else if (e.before) out[`removed_${n}`]++;
    } else if (e.k === "account_quota") out.account_id = e.id;
  }
  return { ...out, groups: [...out.groups] };
}

/**
 * GET .../backup/changes: every change that still waits. `can_cancel` is false for a merge and for a cancellation;
 * `cancellation` marks the latter, with `deletes` when going back deletes old versions itself.
 */
export async function listChanges(env: Env): Promise<Response> {
  const { results } = await env.DB.prepare(
    `SELECT id, at, actor, action, name, accounts, until, entries,
            CASE WHEN json_valid(old) THEN json_extract(old, '$.d') END AS deletes FROM backup_changes
      WHERE until > ?1 AND cancelled_at IS NULL ORDER BY at DESC, id DESC LIMIT 100`,
  )
    .bind(Date.now())
    .all<Record<string, unknown> & { action: string; entries: string; deletes: unknown }>();
  return json({
    changes: results.map(({ entries, deletes, ...r }) => ({
      ...r,
      ...touched(entries),
      cancellation: r.action === CANCEL,
      deletes: r.action === CANCEL && !!deletes,
      can_cancel: r.action !== MERGE && r.action !== CANCEL,
    })),
  });
}

/**
 * POST .../backup/changes/:id/cancel: put back what was there before, within the day. Taking a change back is a change
 * itself: when it would delete more it is asked for, waits and is listed. It cannot be cancelled in turn (that would
 * bring the deletion back under the word "cancel"): whoever wants the change again makes it again.
 */
export async function cancelChange(req: Request, env: Env, actor: string, rawId: string): Promise<Response> {
  const id = parseUlid(rawId);
  const body = (await readJson(req).catch(() => ({}))) as Body;
  const row = await env.DB.prepare("SELECT action, name FROM backup_changes WHERE id = ?1").bind(id).first<{ action: string; name: string }>();
  if (!row) throw new HttpError(404, "change_not_found");
  if (row.action === MERGE) throw new HttpError(409, "cannot_cancel");
  if (row.action === CANCEL) throw new HttpError(409, "is_cancellation");
  const saved = await saveChange(
    env,
    actor,
    async (l) => {
      const c = await env.DB.prepare("SELECT entries, until, cancelled_at FROM backup_changes WHERE id = ?1")
        .bind(id)
        .first<{ entries: string; until: number; cancelled_at: number | null }>();
      if (!c) throw new HttpError(404, "change_not_found");
      if (c.cancelled_at !== null) throw new HttpError(409, "already_cancelled");
      if (c.until <= Date.now()) throw new HttpError(409, "too_late");
      const entries = JSON.parse(c.entries) as Entry[];
      const { results } = await env.DB.prepare("SELECT id, account_id FROM profiles WHERE id IN (SELECT value FROM json_each(?1))")
        .bind(JSON.stringify(entries.filter((e) => e.k === "profile").map((e) => e.id)))
        .all<{ id: string; account_id: string | null }>();
      const back = revert(l.settings, entries, new Map(results.map((r) => [r.id, r.account_id ?? ""])));
      if (back === null) throw new HttpError(409, "changed_meanwhile");
      // a deleted group comes back under its name, which another one may have by now
      for (const [gid, g] of back.groups) if (l.settings.groups.get(gid)?.name !== g.name) await nameFree(env, g.name, gid);
      return { after: back };
    },
    {
      ask: true,
      accepted: accepted(body),
      confirm: body.confirm,
      action: CANCEL,
      target: id,
      name: row.name,
      detail: { action: row.action, name: row.name },
      also: (now) => [env.DB.prepare("UPDATE backup_changes SET cancelled_at = ?2 WHERE id = ?1").bind(id, now)],
    },
  );
  return json({ ok: true, ...saved });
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
    const m = l.meta.get(a);
    if (!m) throw new HttpError(404, "account_not_found");
    if (m.deleting) throw new HttpError(409, "account_deleting");
  }
  for (const a of remA) if (l.settings.accounts.get(a)?.group !== id) throw new HttpError(404, "not_a_member");
  for (const p of remP) if (l.settings.profiles.get(p)?.group !== id) throw new HttpError(404, "not_a_member");
  const { results } = await env.DB.prepare("SELECT p.id AS id, p.account_id AS account_id FROM profiles p JOIN accounts a ON a.id = p.account_id AND a.deleting_at IS NULL WHERE p.id IN (SELECT value FROM json_each(?1))")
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
  const l = await loadForChange(env);
  const after = apply(l.settings, await anyChange(env, l, body.change as Body));
  if (body.accounts === undefined) {
    const cmp = compared(l, after);
    const versions = await countMore(env, l, after, cmp);
    return json({
      affected: cmp.affected,
      tightens: cmp.shrinks,
      check_limit: CHECK_ACCOUNTS,
      // how many versions more go (null: too many accounts to count), and what a save must send back as `confirm`
      versions,
      confirm: confirmToken(l.rev, versions),
      // versions of no account follow the default
      ...(cmp.orphans ? { orphans: await countAccount(env, l, after, "") } : {}),
    });
  }
  const want = ids(body.accounts);
  if (want.length > PREVIEW_ACCOUNTS) bad("too_many_accounts");
  const out = [];
  for (const id of want) {
    const m = l.meta.get(id);
    if (!m) throw new HttpError(404, "account_not_found");
    // frozen: nothing of it goes while it is being deleted or is starting over
    out.push({ id, name: m.name, frozen: m.frozen, ...(await countAccount(env, l, after, id)) });
  }
  return json({ accounts: out });
}

// ---- groups ----

async function groupJson(env: Env, where: string, binds: unknown[], tail: string) {
  const { results } = await env.DB.prepare(
    `SELECT g.id AS id, g.name AS name, ${RULE_KEYS.map((k) => `g.${k} AS ${k}`).join(", ")}, g.storage_limit_bytes AS limit_bytes, g.updated_at AS version, g.updated_by AS updated_by,
            ${foldSql("g.name")} AS sort_name,
            (SELECT COUNT(*) FROM accounts a WHERE a.backup_group_id = g.id AND a.deleting_at IS NULL) AS accounts,
            (SELECT COUNT(*) FROM backup_group_profiles m JOIN profiles p ON p.id = m.profile_id AND p.deleted_at IS NULL
              JOIN accounts a ON a.id = p.account_id AND a.deleting_at IS NULL WHERE m.group_id = g.id) AS profiles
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
    { ask: true, accepted: false, confirm: undefined, action: "backup.group.create", target: id, name: g.name, detail: { ...g.rules, limit_bytes: g.limit } },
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
    { ask: true, accepted: accepted(body), confirm: body.confirm, action: "backup.group.update", target: id, name: g.name, detail: { ...g.rules, limit_bytes: g.limit } },
  );
  const [row] = await groupJson(env, "WHERE g.id = ?1", [id], "");
  return json({ ...publicGroup(row!), ...saved });
}

/**
 * A group goes and its accounts keep its values as their own: every waiting change that names it is told which values
 * those were, so that it can still be taken back.
 */
async function noteCopied(env: Env, s: Settings, groupId: string, now: number): Promise<D1PreparedStatement[]> {
  const copied = copiedBy(s, groupId);
  if (copied.length === 0) return [];
  const { results } = await env.DB.prepare("SELECT id, entries FROM backup_changes WHERE until > ?1 AND cancelled_at IS NULL").bind(now).all<{ id: string; entries: string }>();
  return results.flatMap((r) => {
    const entries = JSON.parse(r.entries) as Entry[];
    const names = entries.some((e) => (e.k === "group" && e.id === groupId) || (e.k === "account_group" && e.after === groupId));
    return names ? [env.DB.prepare("UPDATE backup_changes SET entries = ?2 WHERE id = ?1").bind(r.id, JSON.stringify([...entries, ...copied]))] : [];
  });
}

export async function deleteGroup(req: Request, env: Env, actor: string, rawId: string): Promise<Response> {
  const id = parseUlid(rawId);
  const body = await readJson(req);
  const name = (await env.DB.prepare("SELECT name FROM backup_groups WHERE id = ?1").bind(id).first<{ name: string }>())?.name ?? "";
  let keep: { s: Settings; change: Change } | null = null;
  const saved = await saveChange(env, actor, (l) => (keep = { s: l.settings, change: deleteChange(l.settings, id, body) }).change, {
    also: (now) => (keep!.change.kind === "delete_group" && keep!.change.accounts === "keep_values" ? noteCopied(env, keep!.s, id, now) : []),
    confirm: body.confirm,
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
    { ask: true, accepted: accepted(body), confirm: body.confirm, action: "backup.group.members", target: id, name, detail },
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
    const cond = ["a.backup_group_id = ?1", "a.deleting_at IS NULL", ...searchCond(q, ["a.name"], "a.id", binds)];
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
  const cond = ["m.group_id = ?1", "p.deleted_at IS NULL", "a.deleting_at IS NULL", ...searchCond(q, ["p.name", "a.name"], "a.id", binds)];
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
  const cond = ["a.deleting_at IS NULL", ...searchCond(parsePage(url, { max: 200, dflt: 50 }).q, ["a.name"], "a.id", binds)];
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
     FROM profiles p JOIN accounts a ON a.id = p.account_id AND a.deleting_at IS NULL LEFT JOIN backup_group_profiles m ON m.profile_id = p.id`;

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

export async function groupStorage(env: Env, rawId: string): Promise<Response> {
  const id = parseUlid(rawId);
  if (!(await env.DB.prepare("SELECT 1 AS x FROM backup_groups WHERE id = ?1").bind(id).first())) throw new HttpError(404, "group_not_found");
  // whole accounts: the running counter, no sum. Single profiles of other accounts: summed, for this page only.
  const accounts = await env.DB.prepare("SELECT id, name, used_bytes AS bytes FROM accounts WHERE backup_group_id = ?1 AND deleting_at IS NULL ORDER BY used_bytes DESC, id LIMIT 200")
    .bind(id)
    .all<{ id: string; name: string; bytes: number }>();
  const profiles = await env.DB.prepare(
    `SELECT p.id AS id, p.name AS name, a.id AS account_id, a.name AS account_name FROM backup_group_profiles m
       JOIN profiles p ON p.id = m.profile_id JOIN accounts a ON a.id = p.account_id
      WHERE m.group_id = ?1 AND p.deleted_at IS NULL AND a.deleting_at IS NULL AND a.backup_group_id IS NOT ?1 ORDER BY p.id LIMIT 200`,
  )
    .bind(id)
    .all<{ id: string; name: string; account_id: string; account_name: string }>();
  const sizes = await sizesOf(env, profiles.results.map((p) => p.id));
  return json({ accounts: accounts.results, profiles: profiles.results.map((p) => ({ ...p, bytes: sizes.get(p.id) ?? 0 })) });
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
