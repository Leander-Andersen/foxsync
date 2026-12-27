// Sign-up requests: the list, approve, deny.
import { requireUsableAccount } from "./accountsAdmin";
import { asAdmin } from "./admins";
import type { UserCtx } from "./auth";
import { cursorValues, foldSql, pageOf, parsePage, searchWords } from "./paging";
import { HttpError, auditIfChangedStmt, auditStmt, bad, guard, json, normalizeEmail, parseUlid, readJson, ulid, validName } from "./util";

const COLS = "email, status, created_at, decided_at, decided_by";

/**
 * GET .../signups?status=&q=&limit=&cursor=, newest first. Without `limit` (a page still open from before lists were
 * paged): the newest 200, as before.
 */
export async function listSignups(env: Env, url: URL): Promise<Response> {
  const st = url.searchParams.get("status") ?? "pending";
  if (!["pending", "approved", "denied", "all"].includes(st)) bad("invalid_status");
  if (!url.searchParams.has("limit")) {
    const { results } = await env.DB.prepare(`SELECT ${COLS} FROM signup_requests WHERE (?1 = 'all' OR status = ?1) ORDER BY created_at DESC LIMIT 200`)
      .bind(st)
      .all();
    return json({ signups: results });
  }
  const page = parsePage(url, { max: 200, dflt: 50 });
  const binds: unknown[] = [];
  const bind = (v: unknown) => `?${binds.push(v)}`;
  const where = st === "all" ? [] : [`status = ${bind(st)}`];
  for (const w of searchWords(page.q)) where.push(`instr(${foldSql("email")}, ${bind(w)}) > 0`);
  const sql = () => (where.length ? `WHERE ${where.join(" AND ")}` : "");
  const count = env.DB.prepare(`SELECT COUNT(*) AS n FROM signup_requests ${sql()}`).bind(...binds);
  if (page.cursor) {
    const [at, email] = cursorValues(page.cursor, ["number", "string"]);
    where.push(`(created_at, email) < (${bind(at)}, ${bind(email)})`);
  }
  const list = env.DB.prepare(`SELECT ${COLS} FROM signup_requests ${sql()} ORDER BY created_at DESC, email DESC LIMIT ${bind(page.limit + 1)}`).bind(...binds);
  const [total, rows] = await env.DB.batch([count, list]);
  const out = pageOf((rows?.results ?? []) as { email: string; created_at: number }[], page.limit, (r) => [r.created_at, r.email]);
  return json({ signups: out.rows, next_cursor: out.next_cursor, total: (total?.results[0] as { n: number }).n });
}

/** `actor.label`: what is recorded, when that is not the address the rights go by (an administrator's computer). */
export async function approveSignup(req: Request, env: Env, actor: Pick<UserCtx, "email"> & { label?: string }, rawEmail: string): Promise<Response> {
  const by = actor.label ?? actor.email;
  const email = normalizeEmail(rawEmail);
  const body = await readJson(req);
  let accountId: string | null = null;
  if (body.account_id !== undefined && body.account_id !== null) accountId = parseUlid(body.account_id as string, "invalid_account_id");
  const sr = await env.DB.prepare("SELECT status FROM signup_requests WHERE email = ?1").bind(email).first<{ status: string }>();
  // a denied request can be approved after all (a mistake), at once: the 24 hours only hold back asking again
  if (!sr || (sr.status !== "pending" && sr.status !== "denied")) throw new HttpError(404, "no_pending_signup");
  if (await env.DB.prepare("SELECT 1 AS x FROM identities WHERE email = ?1").bind(email).first()) throw new HttpError(409, "identity_exists");
  const now = Date.now();
  let target = accountId;
  const stmts: D1PreparedStatement[] = [];
  if (accountId) {
    await requireUsableAccount(env, accountId);
    stmts.push(
      guard(
        env,
        `EXISTS (SELECT 1 FROM signup_requests WHERE email = ?1 AND status IN ('pending', 'denied'))
         AND NOT EXISTS (SELECT 1 FROM identities WHERE email = ?1) AND EXISTS (SELECT 1 FROM accounts WHERE id = ?2 AND deleting_at IS NULL)`,
        email,
        accountId,
      ),
    );
  } else {
    const name = body.name === undefined ? email : validName(body.name, 64);
    target = ulid(now);
    stmts.push(
      guard(env, "EXISTS (SELECT 1 FROM signup_requests WHERE email = ?1 AND status IN ('pending', 'denied')) AND NOT EXISTS (SELECT 1 FROM identities WHERE email = ?1)", email),
      env.DB.prepare("INSERT INTO accounts (id, name, created_at) VALUES (?1, ?2, ?3)").bind(target, name, now),
    );
  }
  stmts.push(
    env.DB.prepare("INSERT INTO identities (email, sub, account_id, created_at) VALUES (?1, NULL, ?2, ?3)").bind(email, target, now),
    env.DB.prepare("UPDATE signup_requests SET status = 'approved', decided_at = ?2, decided_by = ?3 WHERE email = ?1").bind(email, now, by),
    auditStmt(env, by, "signup.approve", email, { account_id: target, new_account: accountId === null, was_denied: sr.status === "denied" }),
  );
  await asAdmin(env, actor, stmts).catch(async (e) => {
    // a deletion of the account began since the look above
    if (accountId && e instanceof HttpError && e.code === "conflict_retry") await requireUsableAccount(env, accountId);
    throw e;
  });
  return json({ ok: true, account_id: target }, 201);
}

export async function denySignup(env: Env, actor: UserCtx, rawEmail: string): Promise<Response> {
  const email = normalizeEmail(rawEmail);
  const now = Date.now();
  const [r] = await asAdmin(env, actor, [
    env.DB.prepare("UPDATE signup_requests SET status = 'denied', decided_at = ?2, decided_by = ?3 WHERE email = ?1 AND status = 'pending'").bind(
      email,
      now,
      actor.email,
    ),
    auditIfChangedStmt(env, actor.email, "signup.deny", email),
  ]);
  if ((r?.meta.changes ?? 0) !== 1) throw new HttpError(404, "no_pending_signup");
  return json({ ok: true });
}
