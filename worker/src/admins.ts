// Who is a global administrator: the list, add, remove.
import { bootstrapAdmins, type UserCtx } from "./auth";
import { HttpError, json, normalizeEmail, readJson, ulid } from "./util";

type Row = Record<string, unknown>;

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
  const [r] = await env.DB.batch([
    env.DB.prepare("INSERT OR IGNORE INTO admins (email, added_by, added_at) VALUES (?1, ?2, ?3)").bind(email, actor.email, now),
    env.DB.prepare(
      "INSERT INTO audit_log (id, at, actor_email, action, target, detail) SELECT ?1, ?2, ?3, 'admin.add', ?4, NULL WHERE changes() = 1",
    ).bind(ulid(now), now, actor.email, email),
  ]);
  return json({ ok: true, added: (r?.meta.changes ?? 0) === 1 }, (r?.meta.changes ?? 0) === 1 ? 201 : 200);
}

export async function removeAdmin(env: Env, actor: UserCtx, rawEmail: string): Promise<Response> {
  const email = normalizeEmail(rawEmail);
  const boot = bootstrapAdmins(env);
  if (boot.has(email)) throw new HttpError(409, "bootstrap_admin");
  // Atomic last-admin rule: without a bootstrap admin the last DB admin stays.
  const [r] = await env.DB.batch([
    env.DB.prepare("DELETE FROM admins WHERE email = ?1 AND (?2 = 1 OR (SELECT COUNT(*) FROM admins) > 1)").bind(email, boot.size > 0 ? 1 : 0),
    env.DB.prepare(
      "INSERT INTO audit_log (id, at, actor_email, action, target, detail) SELECT ?1, ?2, ?3, 'admin.remove', ?4, NULL WHERE changes() = 1",
    ).bind(ulid(), Date.now(), actor.email, email),
  ]);
  if ((r?.meta.changes ?? 0) === 1) return json({ ok: true });
  const exists = await env.DB.prepare("SELECT 1 AS x FROM admins WHERE email = ?1").bind(email).first();
  if (!exists) throw new HttpError(404, "admin_not_found");
  throw new HttpError(409, "last_admin");
}
