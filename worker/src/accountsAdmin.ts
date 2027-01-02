// Administration of accounts: the list, one account, disable, quota, update channel, identities, merge.
import { moveUsageStmts } from "./costs";
import { detachedFromList, runList } from "./accessList";
import { listWanted } from "./listConnection";
import { beforeMerge as diagBeforeMerge, mergeAccounts as diagMerge } from "./diag/store";
import { asAdmin } from "./admins";
import { bootstrapAdmins, type UserCtx } from "./auth";
import { cursorValues, foldSql, pageOf, parsePage, searchWords } from "./paging";
import { DUE_AT_SQL } from "./purge";
import { recomputeAccountStmt } from "./quota";
import { MIN_LIMIT_BYTES } from "./retention";
import { inheritedLimit, loadDefaults } from "./retentionConfig";
import { changeStmts, mergeChange, saveChange } from "./backupGroups";
import { HttpError, auditIfChangedStmt, auditStmt, bad, guard, guardedBatch, json, normalizeEmail, parseUlid, readJson, ulid, validName } from "./util";

type Row = Record<string, unknown>;

export async function accountExists(env: Env, id: string): Promise<boolean> {
  return (await env.DB.prepare("SELECT 1 AS x FROM accounts WHERE id = ?1").bind(id).first()) !== null;
}

/** 404 when there is no such account, 409 when it is being deleted: such an account only goes away. */
export async function requireUsableAccount(env: Env, id: string): Promise<void> {
  const a = await env.DB.prepare("SELECT deleting_at FROM accounts WHERE id = ?1").bind(id).first<{ deleting_at: number | null }>();
  if (!a) throw new HttpError(404, "account_not_found");
  if (a.deleting_at !== null) throw new HttpError(409, "account_deleting");
}

// ---- accounts ----

const ACCOUNT_COLS = `a.id AS id, a.name AS name, a.primary_key_id AS primary_key_id, a.disabled_at AS disabled_at, a.created_at AS created_at,
  a.quota_bytes AS quota_bytes, a.used_bytes AS used_bytes, a.update_channel AS update_channel, a.deleting_at AS deleting_at,
  g.id AS group_id, g.name AS group_name, g.storage_limit_bytes AS group_limit`;
const ACCOUNT_FROM = "FROM accounts a LEFT JOIN backup_groups g ON g.id = a.backup_group_id";

type AccountRow = Row & { id: string; used_bytes: number; quota_bytes: number | null; group_id: string | null; group_name: string | null; group_limit: number | null };

// Norwegian order: æ, ø, å come after z, in that order. They are swapped for the three characters that follow z, so the
// database's byte order is the right one; the cursor carries the swapped key, as the database computed it.
const nameKey = [["æ", "{"], ["ø", "|"], ["å", "}"]].reduce((sql, [c, to]) => `replace(${sql}, '${c}', '${to}')`, foldSql("a.name"));

// what a list can be sorted by; the id breaks ties, so a page continues exactly where the one before ended
const SORTS = {
  name: { key: nameKey, desc: false, type: "string" },
  created: { key: "a.created_at", desc: false, type: "number" },
  storage: { key: "a.used_bytes", desc: true, type: "number" },
  seen: { key: "COALESCE((SELECT MAX(d.last_seen_at) FROM devices d WHERE d.account_id = a.id), 0)", desc: true, type: "number" },
} as const;

const STATES = {
  active: "a.disabled_at IS NULL AND a.deleting_at IS NULL",
  disabled: "a.disabled_at IS NOT NULL AND a.deleting_at IS NULL",
  deleting: "a.deleting_at IS NOT NULL",
} as const;

/** The rows as the list answers them: addresses and counts are fetched for these accounts only. */
async function withDetails(env: Env, rows: AccountRow[]) {
  const ids = JSON.stringify(rows.map((r) => r.id));
  const of = (sql: string) => env.DB.prepare(sql).bind(ids);
  const [mails, devs, profs] = await env.DB.batch<Row>([
    of("SELECT account_id, email FROM identities WHERE account_id IN (SELECT value FROM json_each(?1)) ORDER BY created_at, email"),
    of(`SELECT account_id, COUNT(CASE WHEN revoked_at IS NULL THEN 1 END) AS n, MAX(last_seen_at) AS seen FROM devices
         WHERE account_id IN (SELECT value FROM json_each(?1)) GROUP BY account_id`),
    of("SELECT account_id, COUNT(*) AS n FROM profiles WHERE account_id IN (SELECT value FROM json_each(?1)) AND deleted_at IS NULL GROUP BY account_id"),
  ]);
  const emails = new Map<string, string[]>();
  for (const m of mails!.results) {
    const list = emails.get(m.account_id as string);
    if (list) list.push(m.email as string);
    else emails.set(m.account_id as string, [m.email as string]);
  }
  const byAccount = (rs: Row[]) => new Map(rs.map((r) => [r.account_id as string, r]));
  const d = byAccount(devs!.results);
  const p = byAccount(profs!.results);
  const dflt = (await loadDefaults(env)).limit_bytes;
  return rows.map(({ group_id, group_name, group_limit, sort_key: _, ...a }) => ({
    ...a,
    identities: emails.get(a.id) ?? [],
    device_count: (d.get(a.id)?.n as number) ?? 0,
    profile_count: (p.get(a.id)?.n as number) ?? 0,
    bytes: a.used_bytes,
    limit_bytes: a.quota_bytes ?? group_limit ?? dflt,
    last_seen_at: (d.get(a.id)?.seen as number | null) ?? null,
    backup_group: group_id === null ? null : { id: group_id, name: group_name },
  }));
}

/**
 * GET .../accounts?q=&state=&sort=&limit=&cursor=. Every word of q must be in the name or in one of the addresses.
 * Without `limit` (a page still open from before lists were paged): the first 500 by creation, as before.
 */
export async function listAccounts(env: Env, url: URL): Promise<Response> {
  if (!url.searchParams.has("limit")) {
    const { results } = await env.DB.prepare(`SELECT ${ACCOUNT_COLS} ${ACCOUNT_FROM} ORDER BY a.created_at, a.id LIMIT 500`).all<AccountRow>();
    return json({ accounts: await withDetails(env, results) });
  }
  const page = parsePage(url, { max: 200, dflt: 50 });
  const sort = url.searchParams.get("sort") || "name";
  if (!Object.hasOwn(SORTS, sort)) bad("invalid_sort");
  const state = url.searchParams.get("state") || "";
  if (state !== "" && !Object.hasOwn(STATES, state)) bad("invalid_state");
  const s = SORTS[sort as keyof typeof SORTS];

  const binds: unknown[] = [];
  const bind = (v: unknown) => `?${binds.push(v)}`;
  const where: string[] = state ? [STATES[state as keyof typeof STATES]] : [];
  for (const word of searchWords(page.q)) {
    const w = bind(word);
    where.push(`(instr(${foldSql("a.name")}, ${w}) > 0 OR EXISTS (SELECT 1 FROM identities i WHERE i.account_id = a.id AND instr(${foldSql("i.email")}, ${w}) > 0))`);
  }
  const whereSql = where.length ? `WHERE ${where.join(" AND ")}` : "";
  const count = env.DB.prepare(`SELECT COUNT(*) AS n FROM accounts a ${whereSql}`).bind(...binds);

  let after = "";
  if (page.cursor) {
    const [of, key, id] = cursorValues(page.cursor, ["string", s.type, "string"]);
    if (of !== sort) bad("invalid_cursor");
    after = `WHERE (sort_key, id) ${s.desc ? "<" : ">"} (${bind(key)}, ${bind(id)})`;
  }
  const dir = s.desc ? "DESC" : "ASC";
  const list = env.DB.prepare(
    `SELECT * FROM (SELECT ${ACCOUNT_COLS}, ${s.key} AS sort_key ${ACCOUNT_FROM} ${whereSql}) ${after}
      ORDER BY sort_key ${dir}, id ${dir} LIMIT ${bind(page.limit + 1)}`,
  ).bind(...binds);
  const [total, rows] = await env.DB.batch([count, list]);
  const out = pageOf((rows?.results ?? []) as (AccountRow & { sort_key: string | number })[], page.limit, (r) => [sort, r.sort_key, r.id]);
  return json({ accounts: await withDetails(env, out.rows), next_cursor: out.next_cursor, total: (total?.results[0] as { n: number }).n });
}

/** Metadata of one account (names, sizes, last-seen). Never contents. */
/** `own`: the account of the administrator who asks, so that the page can say when a computer is one of their own. */
export async function getAccount(env: Env, id: string, own: string | null): Promise<Response> {
  parseUlid(id);
  const found = await env.DB.prepare(`SELECT ${ACCOUNT_COLS} ${ACCOUNT_FROM} WHERE a.id = ?1`).bind(id).first<AccountRow>();
  if (!found) throw new HttpError(404, "account_not_found");
  const { group_id, group_name, group_limit: _, ...acc } = found;
  const [ids, devs, profs, keys] = await env.DB.batch([
    env.DB.prepare("SELECT email, created_at, last_login_at FROM identities WHERE account_id = ?1 ORDER BY created_at").bind(id),
    env.DB.prepare(
      "SELECT id, name, created_at, last_seen_at, revoked_at FROM devices WHERE account_id = ?1 ORDER BY created_at DESC LIMIT 500",
    ).bind(id),
    env.DB.prepare(`SELECT id, name, key_id, created_at, deleted_at, ${DUE_AT_SQL} AS remove_at FROM profiles WHERE account_id = ?1 ORDER BY created_at LIMIT 1000`).bind(id),
    env.DB.prepare("SELECT key_id, created_at, verifier_source FROM account_keys WHERE account_id = ?1 ORDER BY key_id").bind(id),
  ]);
  const backup_group = group_id === null ? null : { id: group_id, name: group_name };
  return json({ ...acc, own_account: id === own, backup_group, quota_default_bytes: await inheritedLimit(env, id), identities: ids?.results, devices: devs?.results, profiles: profs?.results, keys: keys?.results });
}

/** PATCH /app/api/admin/accounts/:id {name}: put a person's name right (an account approved without one is called by its address). */
export async function renameByAdmin(req: Request, env: Env, actor: UserCtx, id: string): Promise<Response> {
  parseUlid(id);
  const name = validName((await readJson(req)).name, 64);
  await requireUsableAccount(env, id);
  await asAdmin(env, actor, [
    env.DB.prepare("UPDATE accounts SET name = ?1 WHERE id = ?2 AND deleting_at IS NULL").bind(name, id),
    auditIfChangedStmt(env, actor.email, "account.rename", id, { name }),
  ]);
  return json({ id, name });
}

/** PUT /app/api/admin/accounts/:id/update-channel {channel: main | beta | null}: the per-account override for testing (null = follow the server). */
export async function setAccountChannel(req: Request, env: Env, actor: UserCtx, id: string): Promise<Response> {
  parseUlid(id);
  const body = await readJson(req);
  const ch = body.channel;
  if (ch !== null && ch !== "main" && ch !== "beta") throw new HttpError(400, "invalid_channel");
  const cur = await env.DB.prepare("SELECT update_channel FROM accounts WHERE id = ?1").bind(id).first<{ update_channel: string | null }>();
  if (!cur) throw new HttpError(404, "account_not_found");
  await asAdmin(env, actor, [
    env.DB.prepare("UPDATE accounts SET update_channel = ?1 WHERE id = ?2").bind(ch, id),
    auditStmt(env, actor.email, "account.update_channel", id, { from: cur.update_channel, to: ch }),
  ]);
  return json({ ok: true, channel: ch });
}

export async function setDisabled(env: Env, actor: UserCtx, id: string, disabled: boolean): Promise<Response> {
  parseUlid(id);
  if (disabled && !(await accountExists(env, id))) throw new HttpError(404, "account_not_found");
  if (!disabled) await requireUsableAccount(env, id);
  const [r] = await asAdmin(env, actor, [
    disabled
      ? env.DB.prepare("UPDATE accounts SET disabled_at = ?1 WHERE id = ?2 AND disabled_at IS NULL").bind(Date.now(), id)
      : env.DB.prepare("UPDATE accounts SET disabled_at = NULL WHERE id = ?1 AND disabled_at IS NOT NULL AND deleting_at IS NULL").bind(id),
    auditIfChangedStmt(env, actor.email, disabled ? "account.disable" : "account.enable", id),
  ]);
  return json({ ok: true, changed: (r?.meta.changes ?? 0) === 1 });
}

/** Admin: set (bytes) or clear (null) the storage override of one account. Audit logged. */
export async function setQuota(req: Request, env: Env, actor: UserCtx, id: string): Promise<Response> {
  parseUlid(id);
  const body = await readJson(req);
  const q = body.quota_bytes;
  if (q !== null && (typeof q !== "number" || !Number.isSafeInteger(q) || q < 0 || q > 2 ** 50)) bad("invalid_quota_bytes");
  const acc = await env.DB.prepare("SELECT name, quota_bytes, deleting_at FROM accounts WHERE id = ?1").bind(id).first<{ name: string; quota_bytes: number | null; deleting_at: number | null }>();
  if (!acc) throw new HttpError(404, "account_not_found");
  if (acc.deleting_at !== null) throw new HttpError(409, "account_deleting");
  // as for the default limit: a tiny one would make the next cleanup remove all older versions of the account
  if (q !== null && q < MIN_LIMIT_BYTES) throw new HttpError(400, "quota_below_100_mib", { min_bytes: MIN_LIMIT_BYTES });
  // a smaller limit deletes old versions: asked, a day's wait and a line in the list, like every change (DESIGN section 97)
  const saved = await saveChange(env, actor.email, () => ({ kind: "quota", id, quota: q as number | null }), {
    ask: body.v === 2,
    accepted: body.accept_deletions === true,
    confirm: body.confirm,
    action: "account.quota",
    target: id,
    name: acc.name,
    detail: { quota_bytes: q, previous: acc.quota_bytes },
  });
  return json({ ok: true, quota_bytes: q, effective_bytes: q ?? (await inheritedLimit(env, id)), hold_until: saved.hold_until, change_id: saved.change_id });
}

// ---- identities ----

export async function attachIdentity(req: Request, env: Env, actor: UserCtx, accountId: string, ctx?: ExecutionContext): Promise<Response> {
  parseUlid(accountId);
  const body = await readJson(req);
  const email = normalizeEmail(body.email);
  await requireUsableAccount(env, accountId);
  const now = Date.now();
  // it goes on the login list by itself, as an invited address does
  const listed = await listWanted(env);
  await asAdmin(env, actor, [
    guard(env, "EXISTS (SELECT 1 FROM accounts WHERE id = ?1 AND deleting_at IS NULL) AND NOT EXISTS (SELECT 1 FROM identities WHERE email = ?2)", accountId, email),
    ...(listed ? [env.DB.prepare("INSERT OR IGNORE INTO access_list_additions (email, requested_at) VALUES (?1, ?2)").bind(email, now)] : []),
    env.DB.prepare("INSERT INTO identities (email, sub, account_id, created_at) VALUES (?1, NULL, ?2, ?3)").bind(email, accountId, now),
    env.DB.prepare(
      "UPDATE signup_requests SET status = 'approved', decided_at = ?2, decided_by = ?3 WHERE email = ?1 AND status = 'pending'",
    ).bind(email, now, actor.email),
    auditStmt(env, actor.email, "identity.attach", accountId, { email }),
  ]).catch(async (e) => {
    if (!(e instanceof HttpError && e.code === "conflict_retry")) throw e;
    await requireUsableAccount(env, accountId); // a deletion began since the look above
    throw new HttpError(409, "identity_exists");
  });
  if (listed) ctx?.waitUntil(runList(env, Date.now() + 20_000, 1));
  return json({ ok: true, login_list: listed ? "adding" : "no_list" }, 201);
}

export async function detachIdentity(env: Env, actor: UserCtx, accountId: string, rawEmail: string): Promise<Response> {
  parseUlid(accountId);
  const email = normalizeEmail(rawEmail);
  // One statement: the last identity of an account can never be removed, even by two admins at once.
  const [r] = await asAdmin(env, actor, [
    env.DB.prepare(
      `DELETE FROM identities WHERE email = ?1 AND account_id = ?2 AND (SELECT COUNT(*) FROM identities WHERE account_id = ?2) > 1`,
    ).bind(email, accountId),
    auditIfChangedStmt(env, actor.email, "identity.detach", accountId, { email }),
  ]);
  if ((r?.meta.changes ?? 0) === 1) {
    // administrator rights go by address, with or without an account: detaching takes none away, and the page says so
    const still = bootstrapAdmins(env).has(email) || (await env.DB.prepare("SELECT 1 AS x FROM admins WHERE email = ?1").bind(email).first()) !== null;
    // the login list: taken off when foxsync put it there and nobody needs it; the page says which
    return json({ ok: true, still_admin: still, login_list: await detachedFromList(env, email) });
  }
  const exists = await env.DB.prepare("SELECT 1 AS x FROM identities WHERE email = ?1 AND account_id = ?2").bind(email, accountId).first();
  if (!exists) throw new HttpError(404, "identity_not_found");
  throw new HttpError(409, "last_identity");
}

// ---- merge ----

/** Merge `source` into `target`: one atomic D1 batch, guarded so a concurrent merge/delete aborts it whole. */
export async function mergeAccounts(req: Request, env: Env, actor: UserCtx, targetRaw: string): Promise<Response> {
  const target = parseUlid(targetRaw);
  const body = await readJson(req);
  const source = parseUlid(body.source as string, "invalid_source");
  if (source === target) bad("same_account");
  const [t, s] = await env.DB.batch([
    env.DB.prepare("SELECT deleting_at FROM accounts WHERE id = ?1").bind(target),
    env.DB.prepare(
      `SELECT (SELECT COUNT(*) FROM identities WHERE account_id = ?1) AS identities,
              (SELECT COUNT(*) FROM devices WHERE account_id = ?1) AS devices,
              (SELECT COUNT(*) FROM profiles WHERE account_id = ?1) AS profiles,
              (SELECT deleting_at FROM accounts WHERE id = ?1) AS deleting_at
         WHERE EXISTS (SELECT 1 FROM accounts WHERE id = ?1)`,
    ).bind(source),
  ]);
  const into = t?.results[0] as { deleting_at: number | null } | undefined;
  const found = s?.results[0] as { identities: number; devices: number; profiles: number; deleting_at: number | null } | undefined;
  if (!into || !found) throw new HttpError(404, "account_not_found");
  const { deleting_at, ...counts } = found;
  if (into.deleting_at !== null || deleting_at !== null) throw new HttpError(409, "account_deleting");
  if (body.keep_group !== undefined && typeof body.keep_group !== "boolean") bad("invalid_keep_group");
  // the moved profiles follow the target's backup settings, which may keep less: asked, and a day in which the old rules go on
  const kept = await mergeChange(env, actor.email, target, source, body.keep_group === true, {
    ask: body.v === 2,
    accepted: body.accept_deletions === true,
    confirm: body.confirm,
  });
  const db = env.DB;
  const diagAnswers = await diagBeforeMerge(env, target, source);
  await asAdmin(env, actor, [
    ...changeStmts(env, kept.rev),
    guard(env, "(SELECT COUNT(*) FROM accounts WHERE id IN (?1, ?2) AND deleting_at IS NULL) = 2", target, source),
    // a start over under way (startover.ts) finishes first
    guard(env, "NOT EXISTS (SELECT 1 FROM key_resets WHERE account_id IN (?1, ?2))", target, source),
    // computers of the source still have to hear of its removed profiles
    env.DB.prepare("UPDATE removed_profiles SET account_id = ?1 WHERE account_id = ?2").bind(target, source),
    // name clashes get a suffix (the moved profile, not the existing one)
    db
      .prepare(
        `UPDATE profiles SET name = name || ' (merged)'
          WHERE account_id = ?2 AND deleted_at IS NULL
            AND EXISTS (SELECT 1 FROM profiles t WHERE t.account_id = ?1 AND t.deleted_at IS NULL AND t.name = profiles.name)`,
      )
      .bind(target, source),
    db.prepare("UPDATE profiles SET account_id = ?1 WHERE account_id = ?2").bind(target, source),
    // what a computer said about its keys was said of its old account
    db.prepare("UPDATE devices SET keys_reported_at = 0 WHERE account_id IN (?1, ?2) AND keys_reported_at IS NOT NULL").bind(target, source),
    db.prepare("UPDATE devices SET account_id = ?1 WHERE account_id = ?2").bind(target, source),
    db.prepare("UPDATE hardware_blocks SET account_id = ?1 WHERE account_id = ?2").bind(target, source),
    db.prepare("UPDATE hardware_refusals SET account_id = ?1 WHERE account_id = ?2").bind(target, source),
    db.prepare("UPDATE identities SET account_id = ?1 WHERE account_id = ?2").bind(target, source),
    db.prepare("UPDATE account_keys SET account_id = ?1 WHERE account_id = ?2").bind(target, source),
    db.prepare("UPDATE key_endorsements SET account_id = ?1 WHERE account_id = ?2").bind(target, source),
    db.prepare("UPDATE enrollments SET account_id = ?1 WHERE account_id = ?2").bind(target, source),
    db.prepare("INSERT OR IGNORE INTO blob_owners (account_id, blob_id) SELECT ?1, blob_id FROM blob_owners WHERE account_id = ?2").bind(target, source),
    db.prepare("DELETE FROM blob_owners WHERE account_id = ?1").bind(source),
    // the target's primary key stays primary; it only adopts the source's if it had none
    db
      .prepare(
        "UPDATE accounts SET primary_key_id = (SELECT primary_key_id FROM accounts WHERE id = ?2) WHERE id = ?1 AND primary_key_id IS NULL",
      )
      .bind(target, source),
    // what the source had noted about itself is the target's now (design section 117)
    ...["former_addresses", "former_accounts", "former_computers"].map((c) =>
      db
        .prepare(
          `UPDATE accounts SET ${c} = (SELECT json_group_array(value) FROM (SELECT value FROM json_each(COALESCE(accounts.${c}, '[]'))
             UNION SELECT j.value FROM accounts s, json_each(s.${c}) j WHERE s.id = ?2))
            WHERE id = ?1 AND EXISTS (SELECT 1 FROM accounts s WHERE s.id = ?2 AND s.${c} IS NOT NULL)`,
        )
        .bind(target, source),
    ),
    db.prepare("UPDATE problem_reports SET account_id = ?1 WHERE account_id = ?2").bind(target, source),
    ...moveUsageStmts(env, target, source),
    db.prepare("DELETE FROM accounts WHERE id = ?1").bind(source),
    ...kept.stmts,
    recomputeAccountStmt(env, target), // the target now owns the source's blobs too
    auditStmt(env, actor.email, "account.merge", target, { source, ...counts }),
  ]);
  await diagMerge(env, target, source, diagAnswers);
  return json({ ok: true, merged: counts, hold_until: kept.hold_until, change_id: kept.change_id });
}
