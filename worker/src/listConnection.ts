// Which login list the server uses (DESIGN section 100): the three Worker secrets when all are set, else the one an
// administrator connected on the page. The page's token is stored sealed (secretbox.ts), bound to the account and list
// it was given for, and is never in an answer, an audit line, a log or an error.
import { asAdmin } from "./admins";
import type { UserCtx } from "./auth";
import { dropLease, openSql, takeLease } from "./inviteState";
import { ACCOUNT_RE, Failed, LIST_RE, accountsOf, apiBase, cfCall, emailLists, listOf, readList, tokenExpiry, type EmailList } from "./listApi";
import { hasSettingsKey, keyId, open, seal } from "./secretbox";
import { HttpError, auditStmt, bad, guard, json, readJson } from "./util";

/** The name of a list that is made here. */
export const NEW_LIST_NAME = "foxsync-people";

export interface Config {
  source: "secrets" | "page";
  token: string;
  account: string;
  /** the list's id, lower case without dashes */
  list: string;
  name: string | null;
  url: string;
}

interface LinkRow {
  token_box: string | null;
  cf_account: string | null;
  list_id: string | null;
  list_name: string | null;
  token_expires_at: number | null;
  notes_list: string | null;
  notes_name: string | null;
  updated_at: number;
}

export const linkRow = async (env: Env): Promise<LinkRow> => (await env.DB.prepare("SELECT * FROM access_list_link WHERE id = 1").first<LinkRow>())!;

const plain = (id: string) => id.replaceAll("-", "").toLowerCase();
const context = (account: string, list: string) => [account.toLowerCase(), plain(list)];

/** All three are set: they win, whatever the page was told. */
export const secretsSet = (env: Env): boolean => [env.CF_LIST_TOKEN, env.CF_ACCOUNT_ID, env.CF_LIST_ID].every((v) => (v ?? "").trim() !== "");

const config = (env: Env, source: Config["source"], token: string, account: string, list: string, name: string | null): Config => ({
  source,
  token,
  account,
  list: plain(list),
  name,
  url: `${apiBase(env)}/accounts/${account}/gateway/lists/${list}`,
});

/** The list and why there is none to use although one is set up: `locked` is a code of secretbox.ts or "secrets_invalid". */
export async function listSetup(env: Env): Promise<{ cfg: Config | null; locked: string | null; row: LinkRow }> {
  const row = await linkRow(env);
  if (secretsSet(env)) {
    const [token, account, list] = [env.CF_LIST_TOKEN!.trim(), env.CF_ACCOUNT_ID!.trim(), env.CF_LIST_ID!.trim()];
    if (!ACCOUNT_RE.test(account) || !LIST_RE.test(list)) return { cfg: null, locked: "secrets_invalid", row };
    return { cfg: config(env, "secrets", token, account, list, row.notes_list === plain(list) ? row.notes_name : null), locked: null, row };
  }
  if (!row.token_box) return { cfg: null, locked: null, row };
  try {
    const token = await open(env, "cflist", "token", context(row.cf_account!, row.list_id!), row.token_box);
    return { cfg: config(env, "page", token, row.cf_account!, row.list_id!, row.list_name), locked: null, row };
  } catch (e) {
    if (!(e instanceof HttpError)) throw e;
    return { cfg: null, locked: e.code, row };
  }
}

/** null: no login list to talk to, and everything else works without it. */
export const listConfig = async (env: Env): Promise<Config | null> => (await listSetup(env)).cfg;

/** A login list is set up, even if it cannot be used just now: invitations then wait for it. */
export async function listWanted(env: Env): Promise<boolean> {
  const s = await listSetup(env);
  return s.cfg !== null || s.row.token_box !== null;
}

/**
 * What foxsync noted as its own entries speaks of one list. For another one (`to`), the notes are put aside under the
 * old list, never applied to the new one and never dropped; what was put aside for `to` earlier comes back. `present`:
 * what is on the new list now (only that comes back); undefined: not read.
 */
function moveNotes(env: Env, row: LinkRow, to: string, toName: string | null, present?: string[]): D1PreparedStatement[] {
  const db = env.DB;
  const out: D1PreparedStatement[] = [];
  if (row.notes_list !== to) {
    const now = Date.now();
    out.push(
      db
        .prepare(
          `INSERT OR IGNORE INTO access_list_parked (list_id, email, list_name, parked_at)
           SELECT ?1, email, ?2, ?3 FROM (
             SELECT email FROM access_list_ours UNION SELECT email FROM access_list_removals
             UNION SELECT email FROM invites WHERE list_added_by_us = 1
             UNION SELECT alias FROM invites WHERE alias_added_by_us = 1 AND alias IS NOT NULL)
           WHERE email NOT IN (SELECT email FROM access_list_removals WHERE of_deleted = 1)`,
        )
        // "": nobody knows which list they speak of (the secrets were taken away before anything wrote it down)
        .bind(row.notes_list ?? "", row.notes_name, now),
      db.prepare("DELETE FROM access_list_ours"),
      db.prepare("DELETE FROM access_list_removals"),
      // what still misses on the new list is offered in one press
      db.prepare("DELETE FROM access_list_additions"),
      // open invitations go on the new list
      db
        .prepare(
          `UPDATE invites SET list_added_by_us = 0, alias_added_by_us = 0, list_refused = NULL,
             list_state = CASE WHEN ${openSql(1)} THEN 'pending' ELSE 'off' END,
             mail_state = CASE WHEN mail_error = 'list_refused' AND ${openSql(1)} THEN 'queued' ELSE mail_state END,
             mail_error = CASE WHEN mail_error = 'list_refused' AND ${openSql(1)} THEN NULL ELSE mail_error END`,
        )
        .bind(now),
      db
        .prepare(
          `INSERT OR IGNORE INTO access_list_ours (email) SELECT email FROM access_list_parked
           WHERE list_id = ?1 AND (?2 IS NULL OR email IN (SELECT value FROM json_each(?2)))`,
        )
        .bind(to, present ? JSON.stringify(present) : null),
      db.prepare("DELETE FROM access_list_parked WHERE list_id = ?1").bind(to),
      db.prepare("UPDATE invite_state SET list_used = NULL, list_missing = NULL, list_checked_at = NULL, list_error = NULL, list_next_at = NULL WHERE id = 1"),
    );
  }
  out.push(db.prepare("UPDATE access_list_link SET notes_list = ?1, notes_name = ?2 WHERE id = 1").bind(to, toName));
  return out;
}

/**
 * Before anything is done with `cfg`'s list: the notes must speak of it (the secrets can be changed at any time). False:
 * the list's job is running, try later.
 */
export async function settle(env: Env, cfg: Config): Promise<boolean> {
  let row = await linkRow(env);
  if (row.notes_list === cfg.list) return true;
  // a server that used the secrets before these tables: the notes are of their list
  if (row.notes_list === null && cfg.source === "secrets") {
    await env.DB.prepare("UPDATE access_list_link SET notes_list = ?1 WHERE id = 1 AND notes_list IS NULL").bind(cfg.list).run();
    return true;
  }
  const lease = Date.now() + 60_000;
  if (!(await takeLease(env, lease))) return false;
  try {
    row = await linkRow(env);
    if (row.notes_list !== cfg.list) await env.DB.batch(moveNotes(env, row, cfg.list, cfg.name));
    return true;
  } finally {
    await dropLease(env, lease);
  }
}

// ---- connecting on the page ----

const TOKEN_RE = /^[A-Za-z0-9_-]{20,200}$/;

async function given(req: Request) {
  const body = await readJson(req, 2048);
  const token = typeof body.token === "string" ? body.token.trim() : "";
  if (!TOKEN_RE.test(token)) bad("invalid_token");
  const account = body.account_id === undefined || body.account_id === "" ? null : typeof body.account_id === "string" ? body.account_id.trim().toLowerCase() : bad("invalid_account_id");
  if (account !== null && !ACCOUNT_RE.test(account)) bad("invalid_account_id");
  return { body, token, account };
}

/** A failure with a token that is not stored: its kind, and nothing of what Cloudflare said. */
function answerOf(e: unknown): never {
  if (!(e instanceof Failed)) throw e;
  // a token that cannot be one, a wrong account, a missing permission: Cloudflare answers 400, 401 or 403
  const kind = e.kind === "refused" ? "token_refused" : e.kind === "list_not_found" ? "not_found" : e.kind;
  throw new HttpError(502, "list_" + kind);
}

function mayConnect(env: Env): void {
  if (secretsSet(env)) throw new HttpError(409, "list_from_secrets");
  if (!hasSettingsKey(env)) throw new HttpError(409, "no_settings_key");
}

/** POST .../access-list/discover {token, account_id?}: the account and its email lists. Stores nothing. */
export async function discover(req: Request, env: Env): Promise<Response> {
  mayConnect(env);
  // said now, not after the list is chosen
  await keyId(env, "cflist");
  const { token, account: said } = await given(req);
  let account = said;
  let accounts: { id: string; name: string }[] = [];
  if (account === null) {
    try {
      accounts = await accountsOf(env, token);
    } catch (e) {
      // not allowed to list accounts: the administrator types the id
      if (!(e instanceof Failed) || !["token_refused", "refused", "list_not_found"].includes(e.kind)) answerOf(e);
    }
    if (accounts.length !== 1) return json({ accounts, account_id: null, lists: [] });
    account = accounts[0]!.id;
  }
  let lists: EmailList[];
  try {
    lists = await emailLists(env, token, account);
  } catch (e) {
    answerOf(e);
  }
  return json({ accounts, account_id: account, lists: lists.map((l) => ({ id: l.id, name: l.name, count: l.count })) });
}

/** POST .../access-list/connect {token, account_id, list_id} or {token, account_id, create: true}. */
export async function connect(req: Request, env: Env, actor: UserCtx): Promise<Response> {
  mayConnect(env);
  await keyId(env, "cflist");
  const { body, token, account } = await given(req);
  if (account === null) bad("invalid_account_id");
  const create = body.create === true;
  const listId = create ? "" : typeof body.list_id === "string" && LIST_RE.test(body.list_id) ? body.list_id : bad("invalid_list_id");
  const base = `${apiBase(env)}/accounts/${account}/gateway/lists`;
  let list: EmailList;
  let there: Map<string, string>;
  try {
    if (create) {
      if ((await emailLists(env, token, account)).some((l) => l.name === NEW_LIST_NAME)) throw new HttpError(409, "list_name_taken");
      // still an administrator, before something is made at Cloudflare
      await asAdmin(env, actor, [env.DB.prepare("SELECT 1")]);
      list = listOf((await cfCall(token, base, { method: "POST", body: JSON.stringify({ name: NEW_LIST_NAME, type: "EMAIL" }) })).result);
    } else list = listOf((await cfCall(token, `${base}/${listId}`)).result);
    if (list.type !== "EMAIL") throw new HttpError(409, "list_not_email");
    there = await readList(token, `${base}/${list.id}`);
  } catch (e) {
    answerOf(e);
  }
  const expires = (await tokenExpiry(env, token, account)) ?? null;
  const box = await seal(env, "cflist", "token", context(account, list.id), token);

  const lease = Date.now() + 60_000;
  if (!(await takeLease(env, lease))) throw new HttpError(409, "list_busy");
  try {
    const row = await linkRow(env);
    const to = plain(list.id);
    const changing = row.token_box !== null;
    const left =
      row.notes_list === to
        ? []
        : (await env.DB.prepare(
            `SELECT email, max(of_deleted) AS deleted FROM (SELECT email, 0 AS of_deleted FROM access_list_ours UNION ALL SELECT email, of_deleted FROM access_list_removals)
             GROUP BY email ORDER BY email`,
          ).all<{ email: string; deleted: number }>()).results;
    // those of deleted accounts are not noted any longer: said here once
    const deleted = left.filter((r) => r.deleted).map((r) => r.email);
    const parked = left.length - deleted.length;
    await asAdmin(env, actor, [
      // only over what was read above
      guard(env, "EXISTS (SELECT 1 FROM access_list_link WHERE id = 1 AND updated_at = ?1)", row.updated_at),
      env.DB.prepare(
        "UPDATE access_list_link SET token_box = ?1, cf_account = ?2, list_id = ?3, list_name = ?4, token_expires_at = ?5, updated_at = ?6, updated_by = ?7 WHERE id = 1",
      ).bind(box, account, list.id, list.name, expires, Math.max(Date.now(), row.updated_at + 1), actor.email),
      ...moveNotes(env, row, to, list.name, [...there.keys()]),
      env.DB.prepare("UPDATE invite_state SET list_used = ?1, list_error = NULL, list_next_at = NULL WHERE id = 1").bind(there.size),
      auditStmt(env, actor.email, changing ? "access_list.change" : "access_list.connect", null, {
        list: list.name,
        ...(create ? { created: true } : {}),
        ...(changing && row.list_name !== null && row.list_name !== list.name ? { from: row.list_name } : {}),
        ...(parked ? { left_on_old_list: parked } : {}),
        ...(deleted.length ? { deleted_left_on_old_list: deleted.length } : {}),
      }),
    ]);
    return json({ ok: true, list_name: list.name, left_on_old_list: parked, remove_by_hand: deleted });
  } finally {
    await dropLease(env, lease);
  }
}

/** DELETE .../access-list/connection: the token goes. The list at Cloudflare and the notes about it stay. */
export async function disconnect(env: Env, actor: UserCtx): Promise<Response> {
  const lease = Date.now() + 60_000;
  if (!(await takeLease(env, lease))) throw new HttpError(409, "list_busy");
  try {
    const row = await linkRow(env);
    if (row.token_box === null) return json({ ok: true, changed: false });
    await asAdmin(env, actor, [
      env.DB.prepare(
        "UPDATE access_list_link SET token_box = NULL, cf_account = NULL, list_id = NULL, list_name = NULL, token_expires_at = NULL, updated_at = ?1, updated_by = ?2 WHERE id = 1",
      ).bind(Math.max(Date.now(), row.updated_at + 1), actor.email),
      env.DB.prepare("UPDATE invite_state SET list_used = NULL, list_missing = NULL, list_checked_at = NULL, list_error = NULL, list_next_at = NULL WHERE id = 1"),
      auditStmt(env, actor.email, "access_list.disconnect", null, { list: row.list_name }),
    ]);
    return json({ ok: true, changed: true });
  } finally {
    await dropLease(env, lease);
  }
}

/** What foxsync left on lists that are not connected any more. */
export async function formerLists(env: Env): Promise<{ list_id: string; name: string | null; count: number; addresses: string[] }[]> {
  const { results } = await env.DB.prepare(
    `SELECT list_id, max(list_name) AS name, COUNT(*) AS count,
            (SELECT json_group_array(email) FROM (SELECT email FROM access_list_parked q WHERE q.list_id = p.list_id ORDER BY email LIMIT 20)) AS addresses
       FROM access_list_parked p GROUP BY list_id`,
  ).all<{ list_id: string; name: string | null; count: number; addresses: string }>();
  return results.map((r) => ({ ...r, addresses: JSON.parse(r.addresses) as string[] }));
}

/** DELETE .../access-list/former/:id ("unknown" for the one without an id): the administrator has seen to that list. */
export async function forgetFormer(env: Env, actor: UserCtx, raw: string): Promise<Response> {
  const id = raw === "unknown" ? "" : LIST_RE.test(raw) ? plain(raw) : bad("invalid_list_id");
  const found = await env.DB.prepare("SELECT max(list_name) AS name, COUNT(*) AS n FROM access_list_parked WHERE list_id = ?1").bind(id).first<{ name: string | null; n: number }>();
  if (!found?.n) return json({ ok: true, forgotten: 0 });
  await asAdmin(env, actor, [
    env.DB.prepare("DELETE FROM access_list_parked WHERE list_id = ?1").bind(id),
    auditStmt(env, actor.email, "access_list.forget", null, { list: found.name, addresses: found.n }),
  ]);
  return json({ ok: true, forgotten: found.n });
}
