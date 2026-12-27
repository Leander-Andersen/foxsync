// Who is a global administrator: the list, add, remove.
import { bootstrapAdmins, type Actor, type UserCtx } from "./auth";
import { HttpError, auditIfChangedStmt, guard, guardedBatch, json, normalizeEmail, readJson } from "./util";

type Row = Record<string, unknown>;

/**
 * One batch that happens only while the one asking is still an administrator: rights taken away (or an account deleted)
 * since the request came in give nothing back. Answers the results of `stmts`. Every administrator write goes through
 * it, the website's and the command line's (test/workers/admin-writes.test.ts walks the routes).
 */
export async function asAdmin(env: Env, actor: Pick<Actor, "email">, stmts: D1PreparedStatement[]): Promise<D1Result[]> {
  const boot = bootstrapAdmins(env).has(actor.email) ? 1 : 0;
  try {
    const all = await guardedBatch(env, [guard(env, "?1 = 1 OR EXISTS (SELECT 1 FROM admins WHERE email = ?2)", boot, actor.email), ...stmts]);
    return all.slice(1);
  } catch (e) {
    if (e instanceof HttpError && e.code === "conflict_retry" && !boot) {
      if (!(await env.DB.prepare("SELECT 1 AS x FROM admins WHERE email = ?1").bind(actor.email).first())) throw new HttpError(403, "forbidden");
    }
    throw e;
  }
}

export async function listAdmins(env: Env): Promise<Response> {
  const { results } = await env.DB.prepare("SELECT email, added_by, added_at FROM admins ORDER BY added_at").all<Row>();
  const out: Row[] = results.map((r) => ({ ...r, bootstrap: false, removable: true }));
  for (const e of bootstrapAdmins(env)) {
    const existing = out.find((o) => o.email === e);
    if (existing) Object.assign(existing, { bootstrap: true, removable: false });
    else out.push({ email: e, added_by: null, added_at: null, bootstrap: true, removable: false });
  }
  return json({ admins: out });
}

export async function addAdmin(req: Request, env: Env, actor: UserCtx): Promise<Response> {
  const body = await readJson(req);
  const email = normalizeEmail(body.email);
  const now = Date.now();
  const [r] = await asAdmin(env, actor, [
    env.DB.prepare("INSERT OR IGNORE INTO admins (email, added_by, added_at) VALUES (?1, ?2, ?3)").bind(email, actor.email, now),
    auditIfChangedStmt(env, actor.email, "admin.add", email),
  ]);
  return json({ ok: true, added: (r?.meta.changes ?? 0) === 1 }, (r?.meta.changes ?? 0) === 1 ? 201 : 200);
}

export async function removeAdmin(env: Env, actor: UserCtx, rawEmail: string): Promise<Response> {
  const email = normalizeEmail(rawEmail);
  const boot = bootstrapAdmins(env);
  if (boot.has(email)) throw new HttpError(409, "bootstrap_admin");
  // Atomic: without a bootstrap admin the last DB admin stays, and only one who still is an administrator removes.
  const has = boot.size > 0 ? 1 : 0;
  const [r] = await env.DB.batch([
    env.DB.prepare(
      `DELETE FROM admins WHERE email = ?1 AND (?2 = 1 OR (SELECT COUNT(*) FROM admins) > 1)
          AND (?3 = 1 OR EXISTS (SELECT 1 FROM admins WHERE email = ?4))`,
    ).bind(email, has, boot.has(actor.email) ? 1 : 0, actor.email),
    auditIfChangedStmt(env, actor.email, "admin.remove", email),
  ]);
  if ((r?.meta.changes ?? 0) === 1) return json({ ok: true });
  const found = await env.DB.prepare("SELECT (SELECT COUNT(*) FROM admins) AS n FROM admins WHERE email = ?1").bind(email).first<{ n: number }>();
  if (!found) throw new HttpError(404, "admin_not_found");
  if (!has && found.n <= 1) throw new HttpError(409, "last_admin");
  throw new HttpError(403, "forbidden");
}
