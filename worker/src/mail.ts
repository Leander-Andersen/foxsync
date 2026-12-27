// Mail settings (website only, DESIGN section 98) and sendMail. The password is stored sealed (secretbox.ts), bound to
// the server, port and user name it belongs to; it is never in an answer, an audit line or a log.
import { asAdmin } from "./admins";
import type { UserCtx } from "./auth";
import { RELEASE_HOLD, countSend } from "./mailQueue";
import { hasSettingsKey, keyId, open, seal } from "./secretbox";
import { MAX_FROM_NAME, MAX_PER_CONNECTION, PORTS, address, clean, deliver, mailErrorText, validHost, type MailErrorClass, type Outgoing, type SendResult, type Server, type Transport } from "./smtp";
import { socketTransport } from "./smtpSocket";
import { HttpError, auditIfChangedStmt, auditStmt, bad, json, readJson, ulid } from "./util";

let transport: Transport = socketTransport;
/** Tests only: a written conversation instead of a socket (null: the real one again). */
export function setMailTransportForTests(t: Transport | null): void {
  transport = t ?? socketTransport;
}
export const mailTransport = (): Transport => transport;

export interface MailRow {
  host: string;
  port: number;
  username: string;
  password_box: string;
  from_name: string;
  from_address: string;
  per_minute: number;
  per_hour: number;
  per_day: number;
  last_test_at: number | null;
  last_test_error: string | null;
  queue_error: string | null;
  hold_until: number | null;
  hold_error: string | null;
}

export const DEFAULT_LIMITS = { per_minute: 20, per_hour: 200, per_day: 500 };
const MAX_LIMITS = { per_minute: 100, per_hour: 2000, per_day: 10_000 };
export const TESTS_PER_WINDOW = 5;
export const TEST_WINDOW_MS = 10 * 60_000;

export const mailRow = (env: Env) => env.DB.prepare("SELECT * FROM mail_settings WHERE id = 1").first<MailRow>();

const context = (s: { host: string; port: number; username: string }) => [s.host, s.port, s.username];

/** The settings with the password opened. Throws 409 (secretbox.ts) when it cannot be. */
export async function serverOf(env: Env, row: MailRow): Promise<Server> {
  const password = await open(env, "smtp", "password", context(row), row.password_box);
  return { host: row.host, port: row.port, username: row.username, password, from_name: row.from_name, from_address: row.from_address };
}

/**
 * Sends now, without the queue's limits. One result per mail, in order; `error` is a class of smtp.ts, "not_configured",
 * or why the password cannot be opened ("no_settings_key", "settings_key_changed", ...).
 */
export async function sendMail(env: Env, mails: Outgoing[]): Promise<{ to: string; ok: boolean; error?: string; code?: number }[]> {
  const all = (error: string) => mails.map((m) => ({ to: m.to, ok: false, error }));
  const row = await mailRow(env);
  if (!row) return all("not_configured");
  let server: Server;
  try {
    server = await serverOf(env, row);
  } catch (e) {
    if (e instanceof HttpError) return all(e.code);
    throw e;
  }
  const out: SendResult[] = [];
  let failure: { error: MailErrorClass; code?: number } | null = null;
  for (let i = 0; i < mails.length; i += MAX_PER_CONNECTION) {
    const batch = mails.slice(i, i + MAX_PER_CONNECTION);
    // after a connection that failed, do not try again for each batch: a wrong password must not be sent 30 times
    if (failure) out.push(...batch.map((m) => ({ to: m.to, ok: false, ...failure! })));
    else {
      const d = await deliver(transport, server, batch);
      out.push(...d.results);
      failure = d.failure;
    }
  }
  return out.map(({ untried: _, ...r }) => r);
}

/** "login:535" <-> its parts */
export const errorText = (error: string, code?: number) => (code === undefined ? error : `${error}:${code}`);
function errorParts(s: string | null): { error: MailErrorClass; code: number | null } | null {
  if (s === null) return null;
  const [error, code] = s.split(":");
  return { error: error as MailErrorClass, code: code ? Number(code) : null };
}

/** Whether SETTINGS_KEY is there and usable, for the "Check again" button of the page that helps with setting it. */
export async function settingsKey(env: Env): Promise<Response> {
  if (!hasSettingsKey(env)) return json({ state: "no_settings_key", password_locked_with_another: false });
  let id: string;
  try {
    id = await keyId(env, "smtp");
  } catch (e) {
    if (!(e instanceof HttpError)) throw e;
    return json({ state: "invalid_settings_key", password_locked_with_another: false });
  }
  const row = await mailRow(env);
  return json({ state: "ok", password_locked_with_another: row !== null && row.password_box.split(".")[1] !== id });
}

export async function getMail(env: Env): Promise<Response> {
  const row = await mailRow(env);
  let secretMissing = !hasSettingsKey(env);
  let passwordNeeded = false;
  if (!secretMissing) {
    try {
      const id = await keyId(env, "smtp");
      passwordNeeded = row !== null && row.password_box.split(".")[1] !== id;
    } catch (e) {
      if (!(e instanceof HttpError)) throw e;
      secretMissing = true;
    }
  }
  const counts = await env.DB.prepare(
    "SELECT COALESCE(SUM(mail_state IN ('queued','sending')), 0) AS waiting, COALESCE(SUM(mail_state = 'failed'), 0) AS failed FROM invites WHERE withdrawn_at IS NULL AND used_at IS NULL",
  ).first<{ waiting: number; failed: number }>();
  const stopped = errorParts(row?.queue_error ?? null);
  const test = errorParts(row?.last_test_error ?? null);
  const port = row?.port ?? 465;
  const held = (row?.hold_until ?? 0) > Date.now() ? errorParts(row!.hold_error) : null;
  return json({
    configured: row !== null,
    host: row?.host ?? "",
    port,
    username: row?.username ?? "",
    has_password: row !== null,
    password_needed: passwordNeeded,
    from_name: row?.from_name ?? "foxsync",
    from_address: row?.from_address ?? "",
    per_minute: row?.per_minute ?? DEFAULT_LIMITS.per_minute,
    per_hour: row?.per_hour ?? DEFAULT_LIMITS.per_hour,
    per_day: row?.per_day ?? DEFAULT_LIMITS.per_day,
    last_test:
      row?.last_test_at != null
        ? { at: row.last_test_at, ok: test === null, error: test?.error ?? null, smtp_code: test?.code ?? null, message: test ? mailErrorText(test.error, test.code ?? undefined, port) : null }
        : null,
    queue: {
      waiting: counts?.waiting ?? 0,
      failed: counts?.failed ?? 0,
      stopped: stopped ? { error: stopped.error, smtp_code: stopped.code, message: mailErrorText(stopped.error, stopped.code ?? undefined, port) } : null,
      held: held ? { error: held.error, smtp_code: held.code, message: mailErrorText(held.error, held.code ?? undefined, port), until: row!.hold_until } : null,
    },
    secret_missing: secretMissing,
  });
}

function checked<T>(code: string, fn: () => T): T {
  try {
    return fn();
  } catch {
    bad(code);
  }
}

function addressField(v: unknown, code: string): string {
  if (typeof v === "string" && /[^\x00-\x7f]/.test(v)) bad("non_ascii_address");
  return checked(code, () => address(typeof v === "string" ? v.trim() : v, code));
}

function limit(v: unknown, now: number, max: number): number {
  if (v === undefined) return now;
  if (typeof v !== "number" || !Number.isInteger(v) || v < 1 || v > max) bad("invalid_limit");
  return v;
}

export async function putMail(req: Request, env: Env, url: URL, actor: UserCtx): Promise<Response> {
  const body = await readJson(req, 4096);
  const host = validHost(body.host, url.hostname);
  if (host === null) bad("invalid_host");
  const port = body.port;
  if (typeof port !== "number" || !(PORTS as readonly number[]).includes(port)) bad("invalid_port");
  const username = checked("invalid_username", () => clean(body.username, "username", 254));
  if (username === "") bad("invalid_username");
  const fromName = checked("invalid_from_name", () => clean(body.from_name ?? "", "from_name", MAX_FROM_NAME)).trim();
  const fromAddress = addressField(body.from_address, "invalid_from_address");
  let password: string | null = null;
  if (body.password !== undefined && body.password !== "") {
    password = checked("invalid_password", () => clean(body.password, "password", 256));
  }
  const old = await mailRow(env);
  const per_minute = limit(body.per_minute, old?.per_minute ?? DEFAULT_LIMITS.per_minute, MAX_LIMITS.per_minute);
  const per_hour = limit(body.per_hour, old?.per_hour ?? DEFAULT_LIMITS.per_hour, MAX_LIMITS.per_hour);
  const per_day = limit(body.per_day, old?.per_day ?? DEFAULT_LIMITS.per_day, MAX_LIMITS.per_day);
  const same = old !== null && old.host === host && old.port === port && old.username === username;
  // a saved password goes only to the server it was typed for
  if (password === null && !same) bad("password_required");

  const now = Date.now();
  if (password !== null) {
    const box = await seal(env, "smtp", "password", context({ host, port, username }), password);
    await asAdmin(env, actor, [
      env.DB.prepare(
        `INSERT INTO mail_settings (id, host, port, username, password_box, from_name, from_address, per_minute, per_hour, per_day, updated_at, updated_by)
         VALUES (1, ?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11)
         ON CONFLICT (id) DO UPDATE SET host = ?1, port = ?2, username = ?3, password_box = ?4, from_name = ?5, from_address = ?6,
           per_minute = ?7, per_hour = ?8, per_day = ?9, updated_at = ?10, updated_by = ?11, last_test_at = NULL, last_test_error = NULL, queue_error = NULL, hold_until = NULL, holds = 0, hold_error = NULL`,
      ).bind(host, port, username, box, fromName, fromAddress, per_minute, per_hour, per_day, now, actor.email),
      auditStmt(env, actor.email, "mail.update", null, { host, port, username, password_changed: "yes" }),
    ]);
  } else {
    // only over the very connection settings the password belongs to: somebody else may have changed them meanwhile
    const [r] = await asAdmin(env, actor, [
      env.DB.prepare(
        `UPDATE mail_settings SET from_name = ?4, from_address = ?5, per_minute = ?6, per_hour = ?7, per_day = ?8, updated_at = ?9, updated_by = ?10, queue_error = NULL, hold_until = NULL, holds = 0, hold_error = NULL
         WHERE id = 1 AND host = ?1 AND port = ?2 AND username = ?3`,
      ).bind(host, port, username, fromName, fromAddress, per_minute, per_hour, per_day, now, actor.email),
      auditIfChangedStmt(env, actor.email, "mail.update", null, { host, port, username, password_changed: "no" }),
    ]);
    if (r!.meta.changes !== 1) bad("conflict_retry", 409);
  }
  return getMail(env);
}

export async function deleteMail(env: Env, actor: UserCtx): Promise<Response> {
  const [r] = await asAdmin(env, actor, [
    env.DB.prepare("DELETE FROM mail_settings WHERE id = 1"),
    env.DB.prepare("INSERT INTO audit_log (id, at, actor_email, action, target, detail) SELECT ?1, ?2, ?3, 'mail.delete', NULL, NULL WHERE changes() = 1").bind(
      ulid(),
      Date.now(),
      actor.email,
    ),
  ]);
  return json({ ok: true, removed: r?.meta.changes === 1 });
}

/** A test mail to the signed-in administrator's own address and nowhere else. */
export async function testMail(env: Env, actor: UserCtx): Promise<Response> {
  const row = await mailRow(env);
  if (!row) bad("not_configured", 404);
  const to = addressField(actor.email, "invalid_own_address");
  const server = await serverOf(env, row);
  // counted and noted in one statement, so that several requests at once cannot all pass
  const now = Date.now();
  const id = ulid(now);
  const [noted] = await asAdmin(env, actor, [
    env.DB.prepare(
      `INSERT INTO audit_log (id, at, actor_email, action, target, detail)
       SELECT ?1, ?2, ?3, 'mail.test', NULL, NULL WHERE (SELECT COUNT(*) FROM audit_log WHERE action = 'mail.test' AND at > ?4) < ?5`,
    ).bind(id, now, actor.email, now - TEST_WINDOW_MS, TESTS_PER_WINDOW),
  ]);
  if (noted!.meta.changes !== 1) bad("rate_limited", 429);
  let connected = true;
  const { results } = await deliver(transport, server, [{ to, subject: "foxsync test mail", text: "This is a test mail from foxsync. The mail settings work.\n" }], {
    onResult: async (_i, _r, beforeAny) => void (connected = !beforeAny),
  });
  const r = results[0]!;
  const failure = r.ok ? null : errorText(r.error!, r.code);
  await env.DB.batch([
    // the test counts against the limits of the queue like any mail that reached the server
    ...(connected ? [countSend(env, Date.now())] : []),
    ...(r.ok ? [env.DB.prepare(RELEASE_HOLD)] : []),
    env.DB.prepare("UPDATE audit_log SET detail = ?2 WHERE id = ?1").bind(id, JSON.stringify({ ok: r.ok, error: r.error ?? null, smtp_code: r.code ?? null })),
    // only for the settings that were tested; a test that works lets a stopped queue go on
    env.DB.prepare(
      `UPDATE mail_settings SET last_test_at = ?1, last_test_error = ?2, queue_error = CASE WHEN ?2 IS NULL THEN NULL ELSE queue_error END
       WHERE id = 1 AND password_box = ?3`,
    ).bind(Date.now(), failure, row.password_box),
  ]);
  return json({ ok: r.ok, error: r.error ?? null, smtp_code: r.code ?? null, message: r.ok ? null : mailErrorText(r.error!, r.code, row.port), to });
}
