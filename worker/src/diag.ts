// TEMPORARY developer diagnostics — remove before the repo goes public.
//
// POST /api/diag takes a batch of diagnostic events from an agent (device-authenticated like every other
// agent /api/* route) and stores them in D1 table diag_events for the developer to query with
// `wrangler d1 execute`. No admin page, no GUI. Everything sits behind the wrangler var DIAG_ENABLED
// ("true"); otherwise index.ts answers 404 before authentication. Rows live 14 days (pruneDiag, called
// from the daily cron). The agent never sends contents, URLs, pref values or absolute paths; the checks
// here are a second line of defence on the file field. docs/DEPLOY.md lists what to delete.
import type { DeviceCtx } from "./auth";
import { HttpError, bad, json, readJson, ulid } from "./util";

export const DIAG_MAX_BODY = 64 * 1024;
export const DIAG_MAX_EVENTS = 50;
/** At most this many batches per device per hour (the daemon sends one a minute plus a few from the CLI). */
export const DIAG_BATCHES_PER_HOUR = 120;
export const DIAG_RETENTION_MS = 14 * 24 * 3600 * 1000;

const KINDS = new Set(["error", "warn", "timing", "resource", "info"]);
const VERSION_RE = /^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]{1,32})?$/;
const PLAT_RE = /^[a-z0-9_]{1,16}$/;
const EVENT_RE = /^[a-z0-9_.-]{1,48}$/;
const CTRL_RE = /[\u0000-\u001f\u007f]/;
const MAX_FILE = 200;
const MAX_DATA = 1024;
const MAX_DURATION_MS = 7 * 24 * 3600 * 1000;

export function diagEnabled(env: Env): boolean {
  return env.DIAG_ENABLED === "true";
}

interface Row {
  clientTs: number | null;
  kind: string;
  event: string;
  file: string | null;
  duration: number | null;
  data: string | null;
}

function parseEvent(v: unknown): Row {
  if (typeof v !== "object" || v === null || Array.isArray(v)) bad("invalid_event");
  const e = v as Record<string, unknown>;
  if (typeof e.kind !== "string" || !KINDS.has(e.kind)) bad("invalid_kind");
  if (typeof e.event !== "string" || !EVENT_RE.test(e.event)) bad("invalid_event_name");
  let file: string | null = null;
  if (e.file !== undefined && e.file !== null) {
    if (typeof e.file !== "string" || e.file.length > MAX_FILE || CTRL_RE.test(e.file)) bad("invalid_file");
    // profile-relative names only: anything that looks absolute or escapes upwards is not stored
    const abs = e.file.startsWith("/") || e.file.startsWith("~") || /^[A-Za-z]:[\\/]/.test(e.file) || e.file.split(/[\\/]/).includes("..");
    file = abs || e.file === "" ? null : e.file;
  }
  let duration: number | null = null;
  if (e.duration_ms !== undefined && e.duration_ms !== null) {
    if (typeof e.duration_ms !== "number" || !Number.isInteger(e.duration_ms) || e.duration_ms < 0 || e.duration_ms > MAX_DURATION_MS) bad("invalid_duration");
    duration = e.duration_ms;
  }
  let clientTs: number | null = null;
  if (e.t !== undefined && e.t !== null) {
    if (typeof e.t !== "number" || !Number.isSafeInteger(e.t) || e.t < 0) bad("invalid_timestamp");
    clientTs = e.t;
  }
  let data: string | null = null;
  if (e.data !== undefined && e.data !== null) {
    if (typeof e.data !== "object" || Array.isArray(e.data)) bad("invalid_data");
    data = JSON.stringify(e.data);
    if (data.length > MAX_DATA) bad("data_too_large");
  }
  return { clientTs, kind: e.kind, event: e.event, file, duration, data };
}

export async function postDiag(req: Request, env: Env, dev: DeviceCtx): Promise<Response> {
  if (!diagEnabled(env)) throw new HttpError(404, "not_found");
  const body = await readJson(req, DIAG_MAX_BODY);
  const av = body.agent_version;
  if (typeof av !== "string" || av.length > 40 || !VERSION_RE.test(av)) bad("invalid_agent_version");
  if (typeof body.os !== "string" || !PLAT_RE.test(body.os) || typeof body.arch !== "string" || !PLAT_RE.test(body.arch)) bad("invalid_platform");
  if (!Array.isArray(body.events) || body.events.length === 0) bad("invalid_events");
  if (body.events.length > DIAG_MAX_EVENTS) bad("too_many_events", 413);
  const rows = body.events.map(parseEvent); // the whole batch is refused when one event is bad

  const now = Date.now();
  const recent = await env.DB.prepare("SELECT COUNT(DISTINCT batch_id) AS n FROM diag_events WHERE device_id = ?1 AND received_at > ?2")
    .bind(dev.id, now - 3600_000)
    .first<{ n: number }>();
  if ((recent?.n ?? 0) >= DIAG_BATCHES_PER_HOUR) throw new HttpError(429, "rate_limited", { retry_after: 600 });

  const batch = ulid(now);
  const ins = env.DB.prepare(
    `INSERT INTO diag_events (received_at, batch_id, device_id, account_id, agent_version, os, arch, client_ts, kind, event, file, duration_ms, data)
     VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13)`,
  );
  await env.DB.batch(
    rows.map((r) => ins.bind(now, batch, dev.id, dev.accountId, av, body.os as string, body.arch as string, r.clientTs, r.kind, r.event, r.file, r.duration, r.data)),
  );
  return json({ ok: true, stored: rows.length });
}

/** Retention: called by the daily cron (also while the channel is switched off, so the table drains). */
export async function pruneDiag(env: Env, now: number): Promise<void> {
  await env.DB.prepare("DELETE FROM diag_events WHERE received_at < ?1").bind(now - DIAG_RETENTION_MS).run();
}
