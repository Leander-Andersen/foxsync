// Administration of computers.
import { revokeDevice, type UserCtx } from "./auth";
import { HttpError, auditStmt, json, parseUlid } from "./util";

export async function adminRevokeDevice(env: Env, actor: UserCtx, did: string): Promise<Response> {
  parseUlid(did);
  const acc = await env.DB.prepare("SELECT account_id FROM devices WHERE id = ?1").bind(did).first<{ account_id: string | null }>();
  if (!acc || !(await revokeDevice(env, did))) throw new HttpError(404, "device_not_found");
  await auditStmt(env, actor.email, "device.revoke", did, { account_id: acc.account_id, by_admin: true }).run();
  return json({ ok: true });
}
