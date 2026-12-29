// Problem reports (design section 122): a person sends what went wrong; the administrators read it. Unlike synced data
// it is not encrypted: the program's window says so before sending.
import { asAdmin } from "./admins";
import { bootstrapAdmins, type DeviceCtx, type UserCtx } from "./auth";
import { sendMail } from "./mail";
import { mailReady } from "./inviteMail";
import { auditStmt, bad, json, readBody, readJson, step } from "./util";

export const MAX_REPORT_BYTES = 210 * 1024;
export const PER_DAY = 10;
/** Above this many reports in a day, the administrators get no more mails about them until the next. */
const MAILS_PER_DAY = 20;
const ALPHABET = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"; // nothing that reads as something else
const LIST_MAX = 500;

const newNumber = () => Array.from(crypto.getRandomValues(new Uint8Array(4)), (b) => ALPHABET[b % ALPHABET.length]).join("");

export async function submit(req: Request, env: Env, dev: DeviceCtx, origin: string, ctx?: ExecutionContext): Promise<Response> {
  const bytes = await readBody(req, MAX_REPORT_BYTES); // refused by its stated length before anything is read
  let body: string;
  let doc: { format?: unknown; what_went_wrong?: unknown; computer?: { foxsync?: unknown } };
  try {
    body = new TextDecoder("utf-8", { fatal: true, ignoreBOM: false }).decode(bytes);
    doc = JSON.parse(body);
  } catch {
    bad("invalid_report");
  }
  if (typeof doc !== "object" || doc === null || doc.format !== 1 || typeof doc.what_went_wrong !== "string") bad("invalid_report");
  const words = doc.what_went_wrong.slice(0, 200);
  const version = typeof doc.computer?.foxsync === "string" ? doc.computer.foxsync.slice(0, 40) : "";
  const now = Date.now();
  let number = "";
  for (let i = 0; i < 5 && !number; i++) {
    const n = newNumber();
    // the limit is part of the write, so that requests at once cannot all pass
    const r = await env.DB.prepare(
      `INSERT OR IGNORE INTO problem_reports (number, account_id, device_id, device_name, version, words, body, at)
       SELECT ?1, ?2, ?3, COALESCE((SELECT name FROM devices WHERE id = ?3), ''), ?4, ?5, ?6, ?7
       WHERE (SELECT COUNT(*) FROM problem_reports WHERE device_id = ?3 AND at > ?8) < ?9`,
    )
      .bind(n, dev.accountId, dev.id, version, words, body, now, now - 24 * 3600 * 1000, PER_DAY)
      .run();
    if (r.meta.changes === 1) number = n;
    else {
      const sent = await env.DB.prepare("SELECT COUNT(*) AS n FROM problem_reports WHERE device_id = ?1 AND at > ?2").bind(dev.id, now - 24 * 3600 * 1000).first<{ n: number }>();
      if ((sent?.n ?? 0) >= PER_DAY) bad("too_many_reports", 429, { retry_after: 3600 });
    }
  }
  if (!number) bad("conflict_retry", 409);
  const mail = step("reportMail", () => tellAdmins(env, number, version, origin, now), undefined);
  if (ctx) ctx.waitUntil(mail);
  else await mail;
  return json({ number }, 201);
}

async function mailOn(env: Env): Promise<boolean> {
  return (await env.DB.prepare("SELECT value FROM server_settings WHERE key = 'report_mail'").first<{ value: string }>())?.value !== "0";
}

/** A mail to the administrators: that there is a report, its number and the version; nothing of what it says. */
async function tellAdmins(env: Env, number: string, version: string, origin: string, now: number): Promise<void> {
  if (!(await mailOn(env)) || !(await mailReady(env))) return;
  const today = await env.DB.prepare("SELECT COUNT(*) AS n FROM problem_reports WHERE at > ?1").bind(now - 24 * 3600 * 1000).first<{ n: number }>();
  if ((today?.n ?? 0) > MAILS_PER_DAY) return;
  const to = bootstrapAdmins(env);
  for (const r of (await env.DB.prepare("SELECT email FROM admins").all<{ email: string }>()).results) to.add(r.email);
  const v = /^[0-9A-Za-z.+-]{1,40}$/.test(version) ? version : "an unknown version";
  await sendMail(
    env,
    [...to].map((t) => ({
      to: t,
      subject: `foxsync: problem report ${number}`,
      text: `A problem report was sent to your foxsync server.\n\nNumber: ${number}\nfoxsync: ${v}\n\nRead it under Admin, Problem reports, on ${origin}\n`,
    })),
  );
}

type Row = { number: string; at: number; account: string; device: string; version: string; words: string; done: number };
const COLUMNS = `r.number, r.at, COALESCE(a.name, '') AS account, r.device_name AS device, r.version, r.words, r.done_at IS NOT NULL AS done
  FROM problem_reports r LEFT JOIN accounts a ON a.id = r.account_id`;
const view = (r: Row) => ({ ...r, done: !!r.done });

/** A person's own reports and where they stand. */
export async function own(env: Env, accountId: string): Promise<Response> {
  const { results } = await env.DB.prepare(`SELECT ${COLUMNS} WHERE r.account_id = ?1 ORDER BY r.at DESC LIMIT ${LIST_MAX}`).bind(accountId).all<Row>();
  return json({ reports: results.map(view) });
}

export async function list(env: Env): Promise<Response> {
  const { results } = await env.DB.prepare(`SELECT ${COLUMNS} ORDER BY r.done_at IS NOT NULL, r.at DESC LIMIT ${LIST_MAX}`).all<Row>();
  return json({ reports: results.map(view), mail: await mailOn(env), mail_ready: await mailReady(env) });
}

export async function get(env: Env, number: string): Promise<Response> {
  const r = await env.DB.prepare(`SELECT r.body, ${COLUMNS} WHERE r.number = ?1`).bind(number).first<Row & { body: string }>();
  if (!r) bad("not_found", 404);
  const { body, ...row } = r;
  return json({ report: view(row), body });
}

async function exists(env: Env, number: string): Promise<void> {
  if (!(await env.DB.prepare("SELECT 1 AS x FROM problem_reports WHERE number = ?1").bind(number).first())) bad("not_found", 404);
}

export async function markDone(req: Request, env: Env, actor: UserCtx, number: string): Promise<Response> {
  const { done } = await readJson(req);
  if (typeof done !== "boolean") bad("invalid_done");
  await exists(env, number);
  await asAdmin(env, actor, [
    env.DB.prepare("UPDATE problem_reports SET done_at = ?2 WHERE number = ?1").bind(number, done ? Date.now() : null),
    auditStmt(env, actor.email, "report.done", number, { done }),
  ]);
  return json({ ok: true });
}

export async function remove(env: Env, actor: UserCtx, number: string): Promise<Response> {
  await exists(env, number);
  await asAdmin(env, actor, [
    env.DB.prepare("DELETE FROM problem_reports WHERE number = ?1").bind(number),
    auditStmt(env, actor.email, "report.delete", number),
  ]);
  return json({ ok: true });
}

export async function setMail(req: Request, env: Env, actor: UserCtx): Promise<Response> {
  const { mail } = await readJson(req);
  if (typeof mail !== "boolean") bad("invalid_mail");
  await asAdmin(env, actor, [
    env.DB.prepare("INSERT INTO server_settings (key, value, updated_at, updated_by) VALUES ('report_mail', ?1, ?2, ?3) ON CONFLICT(key) DO UPDATE SET value = ?1, updated_at = ?2, updated_by = ?3").bind(mail ? "1" : "0", Date.now(), actor.email),
    auditStmt(env, actor.email, "report.mail", null, { on: mail }),
  ]);
  return json({ ok: true });
}
