// The audit log as administrators read it. It is written with auditStmt (util.ts).
import { bad, json, parseUlid } from "./util";

type Row = Record<string, unknown>;

export async function auditPage(env: Env, url: URL): Promise<Response> {
  const lim = url.searchParams.get("limit");
  let limit = 50;
  if (lim !== null) {
    if (!/^\d{1,3}$/.test(lim)) bad("invalid_limit");
    limit = Math.min(Math.max(parseInt(lim, 10), 1), 200);
  }
  const before = url.searchParams.get("before");
  const beforeId = before ? parseUlid(before, "invalid_before") : null;
  const { results } = await env.DB.prepare(
    `SELECT id, at, actor_email, action, target, detail FROM audit_log WHERE (?1 IS NULL OR id < ?1) ORDER BY id DESC LIMIT ?2`,
  )
    .bind(beforeId, limit)
    .all<Row>();
  return json({
    entries: results.map((r) => ({ ...r, detail: r.detail ? safeParse(r.detail as string) : null })),
    next_before: results.length === limit ? (results[results.length - 1]!.id as string) : null,
  });
}

function safeParse(s: string): unknown {
  try {
    return JSON.parse(s);
  } catch {
    return null;
  }
}
