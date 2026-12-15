import type { DeviceCtx, UserCtx } from "./auth";
import { HttpError, auditStmt, bad, json, readJson } from "./util";

// Web-managed sync control (DESIGN section 20): sync request + account-wide sync settings.

export const PUSH_MIN = 1;
export const PUSH_MAX = 240;
export const POLL_MIN = 1;
export const POLL_MAX = 60;
/** The agent's built-in defaults (reported so a GUI can show them when nothing is set). */
export const DEFAULTS = { push_every_min: 10, poll_every_min: 3, auto_update: true, update_channel: "main" };
/** Minimum gap between two "ask my computers to sync" requests of one account. */
export const REQUEST_GAP_MS = 20_000;

interface Row {
  sync_requested_at: number | null;
  push_every_min: number | null;
  poll_every_min: number | null;
  sync_paused: number;
  auto_update: number | null;
  update_channel: string | null;
}

async function load(env: Env, accountId: string): Promise<Row> {
  const r = await env.DB.prepare("SELECT sync_requested_at, push_every_min, poll_every_min, sync_paused, auto_update, update_channel FROM accounts WHERE id = ?1")
    .bind(accountId)
    .first<Row>();
  if (!r) throw new HttpError(404, "account_not_found");
  return r;
}

function settingsOf(r: Row) {
  return {
    push_every_min: r.push_every_min,
    poll_every_min: r.poll_every_min,
    paused: r.sync_paused === 1,
    // null = not set = the default (on)
    auto_update: r.auto_update === null ? null : r.auto_update === 1,
    // null = not set = the default (main)
    update_channel: r.update_channel === "main" || r.update_channel === "beta" ? r.update_channel : null,
    defaults: DEFAULTS,
    bounds: { push_every_min: [PUSH_MIN, PUSH_MAX], poll_every_min: [POLL_MIN, POLL_MAX] },
  };
}

/** Device GET /api/sync-config: everything a daemon needs on its poll, in one small answer. */
export async function deviceConfig(env: Env, dev: DeviceCtx): Promise<Response> {
  const r = await load(env, dev.accountId);
  return json({ now: Date.now(), sync_requested_at: r.sync_requested_at, settings: settingsOf(r) });
}

/** Device POST /api/devices/me/synced {at}: the device finished a sync cycle (its own clock, sanity-bounded). */
export async function deviceSynced(req: Request, env: Env, dev: DeviceCtx): Promise<Response> {
  const body = await readJson(req);
  const at = body.at;
  const now = Date.now();
  if (typeof at !== "number" || !Number.isSafeInteger(at) || at < 0 || at > now + 10 * 60_000) bad("invalid_at");
  await env.DB.prepare("UPDATE devices SET last_sync_at = ?1 WHERE id = ?2").bind(at, dev.id).run();
  return json({ ok: true });
}

function optMinutes(v: unknown, lo: number, hi: number, code: string): number | null | undefined {
  if (v === undefined) return undefined; // not mentioned: keep
  if (v === null) return null; // back to the default
  if (typeof v !== "number" || !Number.isSafeInteger(v) || v < lo || v > hi) bad(code, 400, { min: lo, max: hi });
  return v;
}

async function applySettings(req: Request, env: Env, accountId: string, actor: string): Promise<Response> {
  const body = await readJson(req);
  const push = optMinutes(body.push_every_min, PUSH_MIN, PUSH_MAX, "invalid_push_every_min");
  const poll = optMinutes(body.poll_every_min, POLL_MIN, POLL_MAX, "invalid_poll_every_min");
  if (body.paused !== undefined && typeof body.paused !== "boolean") bad("invalid_paused");
  if (body.auto_update !== undefined && body.auto_update !== null && typeof body.auto_update !== "boolean") bad("invalid_auto_update");
  const ch = body.update_channel;
  if (ch !== undefined && ch !== null && ch !== "main" && ch !== "beta") bad("invalid_update_channel");
  const cur = await load(env, accountId);
  const next = {
    channel: ch === undefined ? cur.update_channel : ch,
    push: push === undefined ? cur.push_every_min : push,
    poll: poll === undefined ? cur.poll_every_min : poll,
    paused: body.paused === undefined ? cur.sync_paused : body.paused ? 1 : 0,
    auto: body.auto_update === undefined ? cur.auto_update : body.auto_update === null ? null : body.auto_update ? 1 : 0,
  };
  await env.DB.batch([
    env.DB.prepare("UPDATE accounts SET push_every_min = ?1, poll_every_min = ?2, sync_paused = ?3, auto_update = ?4, update_channel = ?6 WHERE id = ?5").bind(next.push, next.poll, next.paused, next.auto, accountId, next.channel),
    auditStmt(env, actor, "account.sync_settings", accountId, { push_every_min: next.push, poll_every_min: next.poll, paused: next.paused === 1, auto_update: next.auto === null ? null : next.auto === 1, update_channel: next.channel }),
    ...(next.channel !== cur.update_channel ? [auditStmt(env, actor, "account.update_channel", accountId, { from: cur.update_channel, to: next.channel })] : []),
  ]);
  return json(settingsOf(await load(env, accountId)));
}

/** Browser GET /app/api/settings and device GET /api/settings. */
export async function getSettings(env: Env, accountId: string): Promise<Response> {
  return json(settingsOf(await load(env, accountId)));
}
/** Browser PUT /app/api/settings (Access + CSRF checks happen in the router). */
export const userPutSettings = (req: Request, env: Env, u: UserCtx, accountId: string) => applySettings(req, env, accountId, u.email);
/** Device PUT /api/settings: the local GUI / `foxsync settings --set` change the account's settings. */
export const devicePutSettings = (req: Request, env: Env, dev: DeviceCtx) => applySettings(req, env, dev.accountId, "device:" + dev.id);

/** Browser POST /app/api/sync-request: every daemon of the account syncs on its next poll. Rate limited. */
export async function userSyncRequest(env: Env, u: UserCtx, accountId: string): Promise<Response> {
  const now = Date.now();
  const r = await env.DB.prepare(
    "UPDATE accounts SET sync_requested_at = ?1 WHERE id = ?2 AND (sync_requested_at IS NULL OR sync_requested_at <= ?3)",
  )
    .bind(now, accountId, now - REQUEST_GAP_MS)
    .run();
  if (!r.meta.changes) {
    const cur = await load(env, accountId);
    const wait = Math.max(1, Math.ceil(((cur.sync_requested_at ?? now) + REQUEST_GAP_MS - now) / 1000));
    throw new HttpError(429, "sync_request_too_soon", { retry_after: wait, sync_requested_at: cur.sync_requested_at });
  }
  await auditStmt(env, u.email, "account.sync_request", accountId).run();
  return json({ sync_requested_at: now }, 201);
}
