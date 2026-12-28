// Mail settings (website only, DESIGN section 98) and sendMail. Two ways of sending: SMTP (smtp.ts) and smtp2go's HTTP
// API (mailApi.ts). The password and the API key are stored sealed (secretbox.ts), the password bound to the server,
// port and user name it belongs to, the key to smtp2go; neither is ever in an answer, an audit line or a log.
import { tallyOf } from "./meter";
import { asAdmin } from "./admins";
import type { UserCtx } from "./auth";
import { API_KEY, DEFAULT_REGION, apiErrorText, deliverApi, isRegion, sendUrl, type Region } from "./mailApi";
import { RELEASE_HOLD, countSend } from "./mailQueue";
import { hasSettingsKey, keyId, open, seal } from "./secretbox";
import { MAX_FROM_NAME, MAX_PER_CONNECTION, PORTS, address, clean, deliver, mailErrorText, validHost, type MailErrorClass, type Outgoing, type SendResult, type Sender, type Transport } from "./smtp";
import { socketTransport } from "./smtpSocket";
import { HttpError, auditIfChangedStmt, bad, json, readJson, ulid } from "./util";

let transport: Transport = socketTransport;
/** Tests only: a written conversation instead of a socket (null: the real one again). */
export function setMailTransportForTests(t: Transport | null): void {
  transport = t ?? socketTransport;
}

export type Method = "smtp" | "api";
export interface MailRow {
  method: Method;
  host: string | null;
  port: number | null;
  username: string | null;
  password_box: string | null;
  api_region: Region | null;
  api_key_box: string | null;
  from_name: string;
  from_address: string;
  who_to_ask: string;
  updated_at: number;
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

export const MAX_WHO_TO_ASK = 200;

const context = (s: { host: string; port: number; username: string }) => [s.host, s.port, s.username];
/** the API key is only ever sent to smtp2go, whichever of its addresses is chosen */
const API_CONTEXT = ["smtp2go"];

/** The sealed secret of the chosen way. */
export const secretBox = (row: MailRow): string => (row.method === "api" ? row.api_key_box : row.password_box) ?? "";

/** The chosen way with its secret opened. Throws 409 (secretbox.ts) when it cannot be. */
export async function senderOf(env: Env, row: MailRow): Promise<Sender> {
  const from = { from_name: row.from_name, from_address: row.from_address };
  if (row.method === "api") {
    const key = await open(env, "smtp", "api_key", API_CONTEXT, row.api_key_box ?? "");
    const account = { url: sendUrl(env, row.api_region ?? DEFAULT_REGION), key, ...from };
    return counting(env, (mails, o) => deliverApi(account, mails, o));
  }
  const s = { host: row.host!, port: row.port!, username: row.username! };
  const password = await open(env, "smtp", "password", context(s), row.password_box ?? "");
  const server = { ...s, password, ...from };
  return counting(env, (mails, o) => deliver(transport, server, mails, o));
}

/** The mails handed over are part of what the request used (meter.ts). */
const counting = (env: Env, send: Sender): Sender => (mails, o) => {
  const t = tallyOf(env);
  if (t) t.mails += mails.length;
  return send(mails, o);
};

/** What happened and what to do, in the words of the chosen way. */
export const problemText = (row: MailRow, error: MailErrorClass, code: number | undefined) =>
  row.method === "api" ? apiErrorText(error, code) : mailErrorText(error, code, row.port ?? 465);

/**
 * Sends now, without the queue's limits. One result per mail, in order; `error` is a class of smtp.ts, "not_configured",
 * or why the password cannot be opened ("no_settings_key", "settings_key_changed", ...).
 */
export async function sendMail(env: Env, mails: Outgoing[]): Promise<{ to: string; ok: boolean; error?: string; code?: number }[]> {
  const all = (error: string) => mails.map((m) => ({ to: m.to, ok: false, error }));
  const row = await mailRow(env);
  if (!row) return all("not_configured");
  let send: Sender;
  try {
    send = await senderOf(env, row);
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
      const d = await send(batch);
      out.push(...d.results);
      failure = d.failure;
    }
  }
  return out.map(({ untried: _, temporary: _t, hold: _h, ...r }) => r);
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
  return json({ state: "ok", password_locked_with_another: row !== null && [row.password_box, row.api_key_box].some((box) => lockedWithAnother(box, id)) });
}

const lockedWithAnother = (box: string | null, id: string) => box !== null && box.split(".")[1] !== id;

export async function getMail(env: Env): Promise<Response> {
  const row = await mailRow(env);
  let secretMissing = !hasSettingsKey(env);
  let passwordNeeded = false;
  let apiKeyNeeded = false;
  if (!secretMissing) {
    try {
      const id = await keyId(env, "smtp");
      passwordNeeded = lockedWithAnother(row?.password_box ?? null, id);
      apiKeyNeeded = lockedWithAnother(row?.api_key_box ?? null, id);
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
  const held = (row?.hold_until ?? 0) > Date.now() ? errorParts(row!.hold_error) : null;
  const port = row?.port ?? 465;
  const problem = (p: { error: MailErrorClass; code: number | null }) => ({ error: p.error, smtp_code: p.code, message: problemText(row!, p.error, p.code ?? undefined) });
  return json({
    configured: row !== null,
    method: row?.method ?? "smtp",
    api_region: row?.api_region ?? DEFAULT_REGION,
    has_api_key: (row?.api_key_box ?? null) !== null,
    api_key_needed: apiKeyNeeded,
    who_to_ask: row?.who_to_ask ?? "",
    host: row?.host ?? "",
    port,
    username: row?.username ?? "",
    has_password: (row?.password_box ?? null) !== null,
    password_needed: passwordNeeded,
    from_name: row?.from_name ?? "foxsync",
    from_address: row?.from_address ?? "",
    per_minute: row?.per_minute ?? DEFAULT_LIMITS.per_minute,
    per_hour: row?.per_hour ?? DEFAULT_LIMITS.per_hour,
    per_day: row?.per_day ?? DEFAULT_LIMITS.per_day,
    last_test:
      row?.last_test_at != null
        ? { at: row.last_test_at, ok: test === null, error: test?.error ?? null, smtp_code: test?.code ?? null, message: test ? problem(test).message : null }
        : null,
    queue: {
      waiting: counts?.waiting ?? 0,
      failed: counts?.failed ?? 0,
      stopped: stopped ? problem(stopped) : null,
      held: held ? { ...problem(held), until: row!.hold_until } : null,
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

const secret = (body: unknown, check: (v: unknown) => string): string | null => (body === undefined || body === "" ? null : check(body));

export async function putMail(req: Request, env: Env, url: URL, actor: UserCtx): Promise<Response> {
  const body = await readJson(req, 4096);
  const old = await mailRow(env);
  // a page from before there were two ways sends no method
  const method = body.method === undefined ? (old?.method ?? "smtp") : body.method;
  if (method !== "smtp" && method !== "api") bad("invalid_method");
  // the other way's settings are carried over as they are
  const next = {
    host: old?.host ?? null,
    port: old?.port ?? null,
    username: old?.username ?? null,
    password_box: old?.password_box ?? null,
    api_region: old?.api_region ?? null,
    api_key_box: old?.api_key_box ?? null,
  };
  let password: string | null = null;
  let apiKey: string | null = null;
  if (method === "smtp") {
    const host = validHost(body.host, url.hostname);
    if (host === null) bad("invalid_host");
    const port = body.port;
    if (typeof port !== "number" || !(PORTS as readonly number[]).includes(port)) bad("invalid_port");
    const username = checked("invalid_username", () => clean(body.username, "username", 254));
    if (username === "") bad("invalid_username");
    password = secret(body.password, (v) => checked("invalid_password", () => clean(v, "password", 256)));
    // a saved password goes only to the server it was typed for
    if (password === null && !(old?.password_box != null && old.host === host && old.port === port && old.username === username)) bad("password_required");
    Object.assign(next, { host, port, username });
  } else {
    const region = body.api_region === undefined ? (old?.api_region ?? DEFAULT_REGION) : body.api_region;
    if (!isRegion(region)) bad("invalid_region");
    apiKey = secret(body.api_key, (v) => {
      const key = typeof v === "string" ? v.trim() : "";
      if (!API_KEY.test(key)) bad("invalid_api_key");
      return key;
    });
    if (apiKey === null && next.api_key_box === null) bad("api_key_required");
    next.api_region = region;
  }
  const fromName = checked("invalid_from_name", () => clean(body.from_name ?? "", "from_name", MAX_FROM_NAME)).trim();
  const fromAddress = addressField(body.from_address, "invalid_from_address");
  const whoToAsk = body.who_to_ask === undefined ? (old?.who_to_ask ?? "") : checked("invalid_who_to_ask", () => clean(body.who_to_ask, "who_to_ask", MAX_WHO_TO_ASK)).trim();
  const per_minute = limit(body.per_minute, old?.per_minute ?? DEFAULT_LIMITS.per_minute, MAX_LIMITS.per_minute);
  const per_hour = limit(body.per_hour, old?.per_hour ?? DEFAULT_LIMITS.per_hour, MAX_LIMITS.per_hour);
  const per_day = limit(body.per_day, old?.per_day ?? DEFAULT_LIMITS.per_day, MAX_LIMITS.per_day);
  if (password !== null) next.password_box = await seal(env, "smtp", "password", context({ host: next.host!, port: next.port!, username: next.username! }), password);
  if (apiKey !== null) next.api_key_box = await seal(env, "smtp", "api_key", API_CONTEXT, apiKey);

  // the last test said something about these; anything else leaves it standing
  const retest =
    !old ||
    old.method !== method ||
    password !== null ||
    apiKey !== null ||
    (method === "smtp" ? old.host !== next.host || old.port !== next.port || old.username !== next.username : old.api_region !== next.api_region);
  const detail =
    method === "smtp"
      ? { host: next.host, port: next.port, username: next.username, password_changed: password === null ? "no" : "yes" }
      : { method, region: next.api_region, key_changed: apiKey === null ? "no" : "yes" };
  const values = [method, next.host, next.port, next.username, next.password_box, next.api_region, next.api_key_box, fromName, fromAddress, whoToAsk, per_minute, per_hour, per_day, Math.max(Date.now(), (old?.updated_at ?? 0) + 1), actor.email];
  const columns = ["method", "host", "port", "username", "password_box", "api_region", "api_key_box", "from_name", "from_address", "who_to_ask", "per_minute", "per_hour", "per_day", "updated_at", "updated_by"];
  // only over what was read above: somebody else may have changed the settings, and with them where a secret goes
  const write = old
    ? env.DB.prepare(
        `UPDATE mail_settings SET ${columns.map((c, i) => `${c} = ?${i + 1}`).join(", ")}, queue_error = NULL, hold_until = NULL, holds = 0, hold_error = NULL${retest ? ", last_test_at = NULL, last_test_error = NULL" : ""}
         WHERE id = 1 AND updated_at = ?${columns.length + 1}`,
      ).bind(...values, old.updated_at)
    : env.DB.prepare(`INSERT INTO mail_settings (id, ${columns.join(", ")}) VALUES (1, ${columns.map((_, i) => `?${i + 1}`).join(", ")}) ON CONFLICT (id) DO NOTHING`).bind(...values);
  const [r] = await asAdmin(env, actor, [write, auditIfChangedStmt(env, actor.email, "mail.update", null, detail)]);
  if (r!.meta.changes !== 1) bad("conflict_retry", 409);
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
  const send = await senderOf(env, row);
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
  const { results } = await send([{ to, subject: "foxsync test mail", text: "This is a test mail from foxsync. The mail settings work.\n" }], {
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
       WHERE id = 1 AND updated_at = ?3`,
    ).bind(Date.now(), failure, row.updated_at),
  ]);
  return json({ ok: r.ok, error: r.error ?? null, smtp_code: r.code ?? null, message: r.ok ? null : problemText(row, r.error!, r.code), to });
}
