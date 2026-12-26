// The routes of the diagnostics module (DESIGN section 101). Without the binding DIAG_DB they all answer 404.
// Events are written by a computer's own login and read by administrators only.
import type { AccountInfo, DeviceCtx, UserCtx } from "../auth";
import { HttpError, auditStmt, bad, json, readJson, sha256hex } from "../util";
import { CODES, STEPS, VERSION_RE, parseEvent, type Event } from "./fields";
import { MAX_EVENTS_PER_DAY, MAX_POSTS_PER_DAY, choiceOf, diagDB, serverOn } from "./store";

const MAX_BODY = 32 * 1024;
const MAX_BATCH = 50;

async function need(env: Env): Promise<D1Database> {
  const db = await diagDB(env);
  if (!db) throw new HttpError(404, "not_found");
  return db;
}

async function state(db: D1Database, accountId: string): Promise<Response> {
  return json({ server_on: await serverOn(db), choice: await choiceOf(db, accountId), account: (await sha256hex("diag:" + accountId)).slice(0, 16) });
}

/** The account's answer; a no deletes what the account had sent. */
async function choose(env: Env, req: Request, accountId: string): Promise<Response> {
  const db = await need(env);
  const body = await readJson(req, 1024);
  if (typeof body.on !== "boolean") bad("invalid_choice");
  await db.batch([
    db
      .prepare("INSERT INTO diag_choices (account_id, answer, at) VALUES (?1, ?2, ?3) ON CONFLICT (account_id) DO UPDATE SET answer = ?2, at = ?3")
      .bind(accountId, body.on ? 1 : 0, Date.now()),
    ...(body.on ? [] : [db.prepare("DELETE FROM diag_events WHERE account_id = ?1").bind(accountId)]),
  ]);
  return state(db, accountId);
}

async function receive(env: Env, req: Request, dev: DeviceCtx): Promise<Response> {
  const db = await need(env);
  if (!(await serverOn(db)) || (await choiceOf(db, dev.accountId)) !== "on") throw new HttpError(409, "diag_off");
  const body = await readJson(req, MAX_BODY);
  if (!Array.isArray(body.events) || body.events.length < 1 || body.events.length > MAX_BATCH) bad("invalid_events");
  const now = Date.now();
  const day = Math.floor(now / 86_400_000);
  const events = body.events.map((e) => parseEvent(e, now)).filter((e): e is Event => e !== null);
  // counted first and in one statement, so that requests side by side cannot pass the limit together
  const used = await db
    .prepare(
      `INSERT INTO diag_usage (device_id, day, events, posts) VALUES (?1, ?2, ?3, 1)
       ON CONFLICT (device_id, day) DO UPDATE SET events = events + ?3, posts = posts + 1 RETURNING events, posts`,
    )
    .bind(dev.id, day, events.length)
    .first<{ events: number; posts: number }>();
  if (!used || used.events > MAX_EVENTS_PER_DAY || used.posts > MAX_POSTS_PER_DAY) throw new HttpError(429, "diag_limit");
  if (events.length) {
    await db.batch(
      events.map((e) =>
        db
          .prepare(
            `INSERT INTO diag_events (account_id, device_id, received_at, at, version, os, os_version, arch, browser, step, code, kind, count, duration_ms, files, bytes, memory_mb)
             VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13, ?14, ?15, ?16, ?17)`,
          )
          .bind(dev.accountId, dev.id, now, e.at, e.version, e.os, e.os_version, e.arch, e.browser, e.step, e.code, e.kind, e.count, e.duration_ms, e.files, e.bytes, e.memory_mb),
      ),
    );
  }
  return json({ stored: events.length });
}

/** Administrators: the groups by step and code, then the single events; names are looked up here, not stored. */
async function adminView(env: Env, url: URL): Promise<Response> {
  const db = await need(env);
  const where: string[] = [];
  const binds: unknown[] = [];
  const filter = (param: string, column: string, ok: (v: string) => boolean) => {
    const v = url.searchParams.get(param);
    if (!v) return;
    if (!ok(v)) bad("invalid_filter");
    binds.push(v);
    where.push(`${column} = ?${binds.length}`);
  };
  filter("computer", "device_id", (v) => /^[0-9A-HJKMNP-TV-Z]{26}$/.test(v));
  filter("version", "version", (v) => VERSION_RE.test(v));
  filter("code", "code", (v) => CODES.includes(v));
  filter("step", "step", (v) => STEPS.includes(v));
  const w = where.length ? "WHERE " + where.join(" AND ") : "";
  const [groups, events, devices, versions] = await db.batch<Record<string, unknown>>([
    db
      .prepare(
        `SELECT step, code, COUNT(DISTINCT device_id) AS computers, SUM(count) AS count, GROUP_CONCAT(DISTINCT version) AS versions,
                MIN(at) AS first, MAX(at) AS last FROM diag_events ${w} GROUP BY step, code ORDER BY last DESC`,
      )
      .bind(...binds),
    db
      .prepare(
        `SELECT device_id, at, version, os, os_version, arch, browser, step, code, kind, count, duration_ms, files, bytes, memory_mb
           FROM diag_events ${w} ORDER BY at DESC, id DESC LIMIT 200`,
      )
      .bind(...binds),
    db.prepare("SELECT DISTINCT device_id FROM diag_events LIMIT 500"),
    db.prepare("SELECT DISTINCT version FROM diag_events ORDER BY version LIMIT 200"),
  ]);
  const ids = devices!.results.map((r) => r.device_id as string);
  const names = new Map<string, { name: string; account: string }>();
  for (let i = 0; i < ids.length; i += 90) {
    const part = ids.slice(i, i + 90);
    const { results } = await env.DB.prepare(
      `SELECT d.id AS id, d.name AS name, a.name AS account FROM devices d LEFT JOIN accounts a ON a.id = d.account_id WHERE d.id IN (${part.map((_, j) => "?" + (j + 1)).join(",")})`,
    )
      .bind(...part)
      .all<{ id: string; name: string; account: string | null }>();
    for (const r of results) names.set(r.id, { name: r.name, account: r.account ?? "" });
  }
  const who = (id: string) => names.get(id) ?? { name: "(removed computer)", account: "" };
  return json({
    server_on: await serverOn(db),
    groups: groups!.results.map((g) => ({ ...g, versions: String(g.versions ?? "").split(",") })),
    events: events!.results.map((e) => ({ ...e, computer: who(e.device_id as string).name, account: who(e.device_id as string).account })),
    computers: ids.map((id) => ({ id, ...who(id) })),
    versions: versions!.results.map((r) => r.version),
  });
}

async function adminSwitch(env: Env, req: Request, actor: UserCtx): Promise<Response> {
  const db = await need(env);
  const body = await readJson(req, 1024);
  if (typeof body.on !== "boolean") bad("invalid_choice");
  await db.prepare("INSERT INTO diag_meta (k, v) VALUES ('server_on', ?1) ON CONFLICT (k) DO UPDATE SET v = ?1").bind(body.on ? "1" : "0").run();
  await auditStmt(env, actor.email, body.on ? "diag.on" : "diag.off", null).run();
  return json({ server_on: body.on });
}

interface Ctx {
  req: Request;
  env: Env;
  url: URL;
  dev: DeviceCtx;
  user: UserCtx;
  acc: AccountInfo;
}
type Add = (method: string, pattern: string, scope: "device" | "user" | "admin", handler: (c: Ctx) => Promise<Response>) => void;

export function diagRoutes(add: Add): void {
  add("GET", "/api/diag", "device", async (c) => state(await need(c.env), c.dev.accountId));
  add("PUT", "/api/diag/choice", "device", (c) => choose(c.env, c.req, c.dev.accountId));
  add("POST", "/api/diag/events", "device", (c) => receive(c.env, c.req, c.dev));
  add("GET", "/app/api/diag", "user", async (c) => state(await need(c.env), c.acc.id));
  add("PUT", "/app/api/diag/choice", "user", (c) => choose(c.env, c.req, c.acc.id));
  add("GET", "/app/api/admin/diag", "admin", (c) => adminView(c.env, c.url));
  add("PUT", "/app/api/admin/diag", "admin", (c) => adminSwitch(c.env, c.req, c.user));
}
