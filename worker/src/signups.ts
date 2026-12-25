// Sign-up requests: the list, approve, deny.
import { accountExists } from "./accountsAdmin";
import type { UserCtx } from "./auth";
import { HttpError, auditStmt, bad, guard, guardedBatch, json, normalizeEmail, parseUlid, readJson, ulid, validName } from "./util";

export async function listSignups(env: Env, url: URL): Promise<Response> {
  const st = url.searchParams.get("status") ?? "pending";
  if (!["pending", "approved", "denied", "all"].includes(st)) bad("invalid_status");
  const { results } = await env.DB.prepare(
    `SELECT email, status, created_at, decided_at, decided_by FROM signup_requests
      WHERE (?1 = 'all' OR status = ?1) ORDER BY created_at DESC LIMIT 200`,
  )
    .bind(st)
    .all();
  return json({ signups: results });
}

export async function approveSignup(req: Request, env: Env, actor: UserCtx, rawEmail: string): Promise<Response> {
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
    if (!(await accountExists(env, accountId))) throw new HttpError(404, "account_not_found");
    stmts.push(
      guard(
        env,
        `EXISTS (SELECT 1 FROM signup_requests WHERE email = ?1 AND status IN ('pending', 'denied'))
         AND NOT EXISTS (SELECT 1 FROM identities WHERE email = ?1) AND EXISTS (SELECT 1 FROM accounts WHERE id = ?2)`,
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
    env.DB.prepare("UPDATE signup_requests SET status = 'approved', decided_at = ?2, decided_by = ?3 WHERE email = ?1").bind(email, now, actor.email),
    auditStmt(env, actor.email, "signup.approve", email, { account_id: target, new_account: accountId === null, was_denied: sr.status === "denied" }),
  );
  await guardedBatch(env, stmts);
  return json({ ok: true, account_id: target }, 201);
}

export async function denySignup(env: Env, actor: UserCtx, rawEmail: string): Promise<Response> {
  const email = normalizeEmail(rawEmail);
  const now = Date.now();
  const [r] = await env.DB.batch([
    env.DB.prepare("UPDATE signup_requests SET status = 'denied', decided_at = ?2, decided_by = ?3 WHERE email = ?1 AND status = 'pending'").bind(
      email,
      now,
      actor.email,
    ),
    env.DB.prepare(
      "INSERT INTO audit_log (id, at, actor_email, action, target, detail) SELECT ?1, ?2, ?3, 'signup.deny', ?4, NULL WHERE changes() = 1",
    ).bind(ulid(now), now, actor.email, email),
  ]);
  if ((r?.meta.changes ?? 0) !== 1) throw new HttpError(404, "no_pending_signup");
  return json({ ok: true });
}
