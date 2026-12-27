// The Cloudflare login list: a Zero Trust list of type EMAIL that the owner's Access policy names (DESIGN section 100).
// The Worker adds invited addresses and takes off the ones it added itself.
//
// The token is a Worker secret. It goes into one request header here and nowhere else: not into the database, an answer,
// an error or a log. What Cloudflare answers is never passed on, only a kind of failure. Account and list id come from
// settings, never from a request.
//
// API: https://developers.cloudflare.com/api/resources/zero_trust/subresources/gateway/subresources/lists/
import { asAdmin } from "./admins";
import { devBypassEnabled } from "./access";
import type { UserCtx } from "./auth";
import { adminAddresses, dropLease, openSql, readState, takeLease, wantedAddresses } from "./inviteState";
import { HttpError, auditStmt, bad, json, readJson, tryNormalizeEmail } from "./util";

/** Entries in one list on Cloudflare's standard plans. */
export const LIST_MAX = 1000;
/** Addresses in one change. */
export const PER_CALL = 50;
const TIMEOUT_MS = 15_000;
const API = "https://api.cloudflare.com/client/v4";
const BACKOFF_MS = { token_refused: 10 * 60_000, list_not_found: 10 * 60_000, refused: 10 * 60_000, rate_limited: 5 * 60_000, unreachable: 60_000, list_full: 10 * 60_000, bad_answer: 10 * 60_000 };
/** Changes of one kind in one slice, when refused ones are looked for. */
const MAX_CHANGES = 40;

export type ListFailure = keyof typeof BACKOFF_MS;
class Failed extends Error {
  constructor(public kind: ListFailure) {
    super(kind);
  }
}

let fetcher: typeof fetch = (i, init) => fetch(i, init);
/** Tests only: a made-up Cloudflare instead of the network (null: the real one again). */
export function setListFetchForTests(f: typeof fetch | null): void {
  fetcher = f ?? ((i, init) => fetch(i, init));
}

interface Config {
  token: string;
  url: string;
}

/** null: no login list is set up (or the ids are not ids), and everything else works without it. */
export function listConfig(env: Env): Config | null {
  const token = (env.CF_LIST_TOKEN ?? "").trim();
  const account = (env.CF_ACCOUNT_ID ?? "").trim();
  const list = (env.CF_LIST_ID ?? "").trim();
  if (!token || !/^[0-9a-f]{32}$/i.test(account) || !/^[0-9a-f]{8}-?[0-9a-f]{4}-?[0-9a-f]{4}-?[0-9a-f]{4}-?[0-9a-f]{12}$/i.test(list)) return null;
  // a made-up server on this machine, for the scenarios only (never where Access protects the site)
  const local = devBypassEnabled(env) && /^http:\/\/127\.0\.0\.1:\d+$/.test(env.CF_API_BASE ?? "") ? env.CF_API_BASE : undefined;
  return { token, url: `${local ?? API}/accounts/${account}/gateway/lists/${list}` };
}

async function request(cfg: Config, path: string, init: RequestInit): Promise<Record<string, unknown>> {
  let res: Response;
  try {
    res = await fetcher(cfg.url + path, {
      ...init,
      // a redirect would take the token somewhere else
      redirect: "manual",
      signal: AbortSignal.timeout(TIMEOUT_MS),
      headers: { authorization: "Bearer " + cfg.token, "content-type": "application/json" },
    });
  } catch {
    throw new Failed("unreachable");
  }
  if (res.status === 401 || res.status === 403) throw new Failed("token_refused");
  if (res.status === 404) throw new Failed("list_not_found");
  if (res.status === 429) throw new Failed("rate_limited");
  if (res.status >= 500 || (res.status >= 300 && res.status < 400)) throw new Failed("unreachable");
  let body: unknown;
  try {
    body = await res.json();
  } catch {
    throw new Failed(res.ok ? "unreachable" : "refused");
  }
  const b = body as Record<string, unknown> | null;
  if (!res.ok || !b || b.success !== true) throw new Failed("refused");
  return b;
}

/**
 * Every address on the list: lower case -> as it is written there. Anything but the whole list is an error: a short or
 * odd answer must not look like "nobody is on it", or a removal would be forgotten.
 */
async function readList(cfg: Config): Promise<Map<string, string>> {
  const out = new Map<string, string>();
  let seen = 0;
  let total = 0;
  for (let page = 1; page <= 10; page++) {
    const b = await request(cfg, `/items?per_page=1000&page=${page}`, { method: "GET" });
    const count = (b.result_info as { total_count?: unknown } | undefined)?.total_count;
    if (typeof count !== "number") throw new Failed("bad_answer");
    total = count;
    const items = Array.isArray(b.result) ? (b.result as { value?: unknown }[]) : b.result === null && total === 0 ? [] : null;
    if (items === null) throw new Failed("bad_answer");
    for (const i of items) {
      if (typeof i?.value !== "string") throw new Failed("bad_answer");
      out.set(i.value.trim().toLowerCase(), i.value);
    }
    seen += items.length;
    if (seen >= total || items.length === 0) break;
  }
  if (seen !== total) throw new Failed("bad_answer");
  return out;
}

async function changeList(cfg: Config, kind: "append" | "remove", addresses: string[]): Promise<void> {
  // no description: names do not belong there
  const body = kind === "append" ? { append: addresses.map((value) => ({ value })) } : { remove: addresses };
  await request(cfg, "", { method: "PATCH", body: JSON.stringify(body) });
}

/**
 * One refused address must not block the others: a refused change is made again in halves, down to the one address.
 * `left`: not tried, because there were too many refusals for one slice. Any other failure ends everything.
 */
async function changeInParts(cfg: Config, kind: "append" | "remove", addresses: string[]) {
  const out = { done: [] as string[], refused: [] as string[], left: [] as string[] };
  const parts = addresses.length ? [addresses] : [];
  for (let calls = 0; parts.length; calls++) {
    if (calls === MAX_CHANGES) {
      out.left = parts.flat();
      break;
    }
    const part = parts.shift()!;
    try {
      await changeList(cfg, kind, part);
      out.done.push(...part);
    } catch (e) {
      if (!(e instanceof Failed) || e.kind !== "refused") throw e;
      if (part.length === 1) out.refused.push(part[0]!);
      else parts.unshift(part.slice(0, part.length >> 1), part.slice(part.length >> 1));
    }
  }
  return out;
}

/** Notes what is about to be added as ours, before the call: what a cut-off call added is then not taken for a hand's. */
const ownStmts = (env: Env, addresses: string[]) => {
  const list = JSON.stringify(addresses);
  return [
    env.DB.prepare("INSERT OR IGNORE INTO access_list_ours (email) SELECT value FROM json_each(?1)").bind(list),
    env.DB.prepare("UPDATE invites SET list_added_by_us = 1 WHERE email IN (SELECT value FROM json_each(?1))").bind(list),
    env.DB.prepare("UPDATE invites SET alias_added_by_us = 1 WHERE alias IN (SELECT value FROM json_each(?1))").bind(list),
  ];
};

/** These are not ours (any more): taken off the list, or refused and so never on it. */
const disownStmts = (env: Env, addresses: string[]) => {
  const list = JSON.stringify(addresses);
  return [
    env.DB.prepare("DELETE FROM access_list_ours WHERE email IN (SELECT value FROM json_each(?1))").bind(list),
    env.DB.prepare("UPDATE invites SET list_added_by_us = 0 WHERE email IN (SELECT value FROM json_each(?1))").bind(list),
    env.DB.prepare("UPDATE invites SET alias_added_by_us = 0 WHERE alias IN (SELECT value FROM json_each(?1))").bind(list),
  ];
};

/**
 * The entries foxsync added for invitations that are withdrawn or expired go into access_list_removals; from then on
 * there is one way off the list, for them and for deleted accounts.
 */
export async function releaseClosed(env: Env): Promise<void> {
  const now = Date.now();
  const closed = "used_at IS NULL AND (withdrawn_at IS NOT NULL OR expires_at <= ?1)";
  await env.DB.batch([
    env.DB.prepare(
      `INSERT OR IGNORE INTO access_list_removals (email, requested_at)
       SELECT email, ?1 FROM invites WHERE ${closed} AND list_added_by_us = 1
       UNION SELECT alias, ?1 FROM invites WHERE ${closed} AND alias_added_by_us = 1 AND alias IS NOT NULL`,
    ).bind(now),
    env.DB.prepare(
      `UPDATE invites SET list_added_by_us = 0, alias_added_by_us = 0, list_state = 'off'
       WHERE ${closed} AND (list_added_by_us = 1 OR alias_added_by_us = 1 OR list_state <> 'off')`,
    ).bind(now),
  ]);
  // whatever way an address stopped being needed: detached from its account, account deleted, invitation replaced
  const ours = (await env.DB.prepare("SELECT email FROM access_list_ours").all<{ email: string }>()).results;
  if (ours.length === 0) return;
  const wanted = await wantedAddresses(env);
  const unneeded = ours.map((r) => r.email).filter((e) => !wanted.has(e));
  if (unneeded.length === 0) return;
  await env.DB.prepare("INSERT OR IGNORE INTO access_list_removals (email, requested_at) SELECT value, ?2 FROM json_each(?1)").bind(JSON.stringify(unneeded), now).run();
}

export type DetachedAddress = "leaving" | "needed" | "by_hand" | "no_list";

/** What becomes of an address on the login list that was just taken off an account. */
export async function detachedFromList(env: Env, email: string): Promise<DetachedAddress> {
  await releaseClosed(env);
  if (!listConfig(env)) return "no_list";
  const ours = await env.DB.prepare("SELECT 1 AS x FROM access_list_ours WHERE email = ?1").bind(email).first();
  if ((await wantedAddresses(env)).has(email)) return "needed";
  return ours ? "leaving" : "by_hand";
}

type Pending = { email: string; alias: string | null };

/** One slice: up to PER_CALL addresses to take off and about as many to add. */
async function syncSlice(env: Env, cfg: Config): Promise<"more" | "done"> {
  const [adds, rems] = await env.DB.batch([
    env.DB.prepare(
      `SELECT email, alias FROM invites WHERE list_state = 'pending' AND withdrawn_at IS NULL AND (used_at IS NOT NULL OR expires_at > ?1)
       ORDER BY created_at, email`,
    ).bind(Date.now()),
    env.DB.prepare("SELECT email FROM access_list_removals ORDER BY refused, tries, requested_at, email LIMIT ?1").bind(PER_CALL),
  ]);
  const pending = adds!.results as Pending[];
  const removals = (rems!.results as { email: string }[]).map((r) => r.email);
  if (pending.length === 0 && removals.length === 0) return "done";

  const there = await readList(cfg);
  let removed = 0;
  if (removals.length) {
    const wanted = await wantedAddresses(env);
    const written = new Map(removals.filter((e) => there.has(e) && !wanted.has(e)).map((e) => [there.get(e)!, e]));
    let parts;
    try {
      parts = await changeInParts(cfg, "remove", [...written.keys()]);
    } catch (e) {
      // only the rows of this call move back in the order
      await env.DB.prepare("UPDATE access_list_removals SET tries = tries + 1 WHERE email IN (SELECT value FROM json_each(?1))").bind(JSON.stringify(removals)).run();
      throw e;
    }
    removed = parts.done.length;
    const stay = new Set([...parts.refused, ...parts.left].map((e) => written.get(e)!));
    const over = removals.filter((e) => !stay.has(e));
    await env.DB.batch([
      env.DB.prepare("DELETE FROM access_list_removals WHERE email IN (SELECT value FROM json_each(?1))").bind(JSON.stringify(over)),
      // somebody who is needed again stays ours; what is off the list is not
      ...disownStmts(env, over.filter((e) => !wanted.has(e))),
      env.DB.prepare("UPDATE access_list_removals SET refused = 1, tries = tries + 1 WHERE email IN (SELECT value FROM json_each(?1))").bind(
        JSON.stringify(parts.refused.map((e) => written.get(e)!)),
      ),
    ]);
  }

  let free = LIST_MAX - (there.size - removed);
  const append = new Set<string>();
  const done: { email: string; alias: string | null }[] = [];
  let full = false;
  let more = false;
  for (const p of pending) {
    const missing = [p.email, p.alias].filter((e): e is string => e !== null && !there.has(e) && !append.has(e));
    // whoever is on the list already is done, however far back and however full the list
    if (missing.length > 0) {
      if (done.length >= PER_CALL / 2) {
        more = true;
        continue;
      }
      if (missing.length > free) {
        full = true;
        continue;
      }
      free -= missing.length;
      for (const e of missing) append.add(e);
    }
    done.push(p);
  }
  if (append.size) await env.DB.batch(ownStmts(env, [...append]));
  const parts = await changeInParts(cfg, "append", [...append]);
  const refused = new Set(parts.refused);
  const left = new Set(parts.left);
  const marks = done
    .filter((p) => !left.has(p.email) && !(p.alias !== null && left.has(p.alias)))
    .map((p) => ({ email: p.email, bad: refused.has(p.email) ? 1 : 0, refused: refused.has(p.email) ? p.email : p.alias !== null && refused.has(p.alias) ? p.alias : null }));
  const nothingWorked = parts.refused.length > 0 && parts.done.length === 0;
  await env.DB.batch([
    ...disownStmts(env, [...parts.refused, ...parts.left]),
    env.DB.prepare(
      // a refused second address leaves the invitation usable with the first; a refused first one gets no mail
      `UPDATE invites SET
         list_state = CASE WHEN list_state <> 'pending' THEN list_state WHEN j.bad THEN 'failed' ELSE 'done' END,
         list_refused = j.refused,
         mail_error = CASE WHEN j.bad AND mail_state = 'queued' THEN 'list_refused' ELSE mail_error END,
         mail_state = CASE WHEN j.bad AND mail_state = 'queued' THEN 'failed' ELSE mail_state END
       FROM (SELECT json_extract(value, '$.email') AS email, json_extract(value, '$.bad') AS bad, json_extract(value, '$.refused') AS refused FROM json_each(?1)) AS j
       WHERE invites.email = j.email`,
    ).bind(JSON.stringify(marks)),
    env.DB.prepare("UPDATE invite_state SET list_used = ?1, list_error = ?2, list_next_at = ?3 WHERE id = 1").bind(
      there.size - removed + parts.done.length,
      full ? "list_full" : nothingWorked ? "refused" : null,
      full ? Date.now() + BACKOFF_MS.list_full : null,
    ),
  ]);
  if (full) return "done";
  return more || parts.left.length > 0 || removals.length === PER_CALL ? "more" : "done";
}

async function failed(env: Env, e: unknown): Promise<void> {
  if (!(e instanceof Failed)) throw e;
  await env.DB.prepare("UPDATE invite_state SET list_error = ?1, list_next_at = ?2 WHERE id = 1").bind(e.kind, Date.now() + BACKOFF_MS[e.kind]).run();
}

/** Adds and removes what waits, slice by slice until `until`; `slices` limits a run that a page drives. */
export async function runList(env: Env, until: number, slices = Infinity): Promise<void> {
  await releaseClosed(env);
  const cfg = listConfig(env);
  if (!cfg) return;
  // invited before there was a list
  await env.DB.prepare(`UPDATE invites SET list_state = 'pending' WHERE list_state = 'off' AND ${openSql(1)}`).bind(Date.now()).run();
  const waiting = await env.DB.prepare(
    "SELECT 1 AS x WHERE EXISTS (SELECT 1 FROM invites WHERE list_state = 'pending') OR EXISTS (SELECT 1 FROM access_list_removals)",
  ).first();
  if (!waiting) return;
  const state = await readState(env);
  if ((state.list_next_at ?? 0) > Date.now()) return;
  const lease = Date.now() + 120_000;
  if (!(await takeLease(env, lease))) return;
  try {
    for (let i = 0; i < slices && Date.now() < until; i++) if ((await syncSlice(env, cfg)) === "done") break;
  } catch (e) {
    await failed(env, e);
  } finally {
    await dropLease(env, lease);
  }
}

async function compare(env: Env, cfg: Config) {
  const there = await readList(cfg);
  const wanted = await wantedAddresses(env);
  const missing = [...wanted].filter((e) => !there.has(e)).sort();
  const extra = [...there.keys()].filter((e) => !wanted.has(e)).sort();
  await env.DB.prepare(
    "UPDATE invite_state SET list_used = ?1, list_missing = ?2, list_checked_at = ?3, list_error = NULL, list_next_at = NULL WHERE id = 1",
  )
    .bind(there.size, missing.length, Date.now())
    .run();
  return { there, wanted, missing, extra };
}

/** Once a day: compare and store the numbers for the page. Changes nothing on the list. */
export async function nightlyCompare(env: Env): Promise<void> {
  const cfg = listConfig(env);
  if (!cfg) return;
  const s = await readState(env);
  if ((s.list_checked_at ?? 0) > Date.now() - 24 * 3600_000 || (s.list_next_at ?? 0) > Date.now()) return;
  try {
    await compare(env, cfg);
  } catch (e) {
    await failed(env, e);
  }
}

/** A route's call to Cloudflare: a failure is an answer with its kind, and nothing of what was said. */
async function asked<T>(env: Env, fn: (cfg: Config) => Promise<T>): Promise<T> {
  const cfg = listConfig(env);
  if (!cfg) throw new HttpError(409, "list_not_set_up");
  try {
    return await fn(cfg);
  } catch (e) {
    if (!(e instanceof Failed)) throw e;
    await failed(env, e);
    throw new HttpError(502, "list_" + (e.kind === "list_not_found" ? "not_found" : e.kind));
  }
}

/** GET .../access-list/check. Without a list: who to add by hand. */
export async function checkList(env: Env): Promise<Response> {
  if (!listConfig(env)) {
    return json({ configured: false, missing: [...(await wantedAddresses(env))].sort(), extra: [], used: null, max: LIST_MAX });
  }
  const c = await asked(env, (cfg) => compare(env, cfg));
  const asking = new Set(
    (await env.DB.prepare("SELECT email FROM signup_requests WHERE status = 'pending'").all<{ email: string }>()).results.map((r) => r.email),
  );
  return json({
    configured: true,
    missing: c.missing,
    extra: c.extra.map((email) => ({ email, asking: asking.has(email) })),
    used: c.there.size,
    max: LIST_MAX,
  });
}

async function addressList(req: Request): Promise<string[]> {
  const body = await readJson(req);
  const v = body.emails;
  if (!Array.isArray(v) || v.length < 1 || v.length > 100) bad("invalid_emails");
  // an entry put there by hand need not look like an address of ours; it is matched as written, in lower case
  return [...new Set(v.map((e) => (typeof e === "string" && e.length <= 320 ? e.trim().toLowerCase() : bad("invalid_emails"))))];
}

/** POST .../access-list/add {emails}: only addresses that belong there. */
export async function addToList(req: Request, env: Env, actor: UserCtx): Promise<Response> {
  const asked_ = await addressList(req);
  return asked(env, async (cfg) => {
    const wanted = await wantedAddresses(env);
    const there = await readList(cfg);
    const append = asked_.filter((e) => wanted.has(e) && tryNormalizeEmail(e) === e && !there.has(e));
    if (there.size + append.length > LIST_MAX) throw new HttpError(409, "list_full", { needed: append.length, free: Math.max(LIST_MAX - there.size, 0) });
    let added: string[] = [];
    let refused: string[] = [];
    if (append.length) {
      await asAdmin(env, actor, ownStmts(env, append));
      const parts = await changeInParts(cfg, "append", append);
      [added, refused] = [parts.done, [...parts.refused, ...parts.left]];
      await env.DB.batch([
        ...disownStmts(env, refused),
        env.DB.prepare("DELETE FROM access_list_removals WHERE email IN (SELECT value FROM json_each(?1))").bind(JSON.stringify(added)),
        env.DB.prepare("UPDATE invite_state SET list_used = ?1, list_missing = max(coalesce(list_missing, 0) - ?2, 0) WHERE id = 1").bind(there.size + added.length, added.length),
        ...(added.length ? [auditStmt(env, actor.email, "access_list.add", null, { addresses: added })] : []),
      ]);
    }
    return json({ ok: true, added: added.length, refused });
  });
}

/** POST .../access-list/remove {emails}: only entries foxsync knows nothing about, and never an administrator. */
export async function removeFromList(req: Request, env: Env, actor: UserCtx): Promise<Response> {
  const asked_ = await addressList(req);
  const admins = await adminAddresses(env);
  if (asked_.some((e) => e === actor.email || admins.has(e))) throw new HttpError(409, "address_of_admin");
  const wanted = await wantedAddresses(env);
  if (asked_.some((e) => wanted.has(e))) throw new HttpError(409, "address_in_use");
  return asked(env, async (cfg) => {
    const there = await readList(cfg);
    const remove = asked_.filter((e) => there.has(e));
    if (remove.length) {
      // still an administrator, and what is about to be removed is written down; what follows the call records it
      const at = Date.now();
      await asAdmin(env, actor, [auditStmt(env, actor.email, "access_list.remove", null, { addresses: remove })]);
      try {
        await changeList(cfg, "remove", remove.map((e) => there.get(e)!));
      } catch (e) {
        // nothing was removed: the line would say otherwise
        await env.DB.prepare("DELETE FROM audit_log WHERE action = 'access_list.remove' AND actor_email = ?1 AND at >= ?2").bind(actor.email, at).run();
        throw e;
      }
      await env.DB.batch([
        ...disownStmts(env, remove),
        env.DB.prepare("DELETE FROM access_list_removals WHERE email IN (SELECT value FROM json_each(?1))").bind(JSON.stringify(remove)),
        env.DB.prepare("UPDATE invite_state SET list_used = ?1 WHERE id = 1").bind(there.size - remove.length),
      ]);
    }
    return json({ ok: true, removed: remove.length });
  });
}
