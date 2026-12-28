// What the routes of the diagnostics module do (DESIGN section 101; they are listed in routes/diag.ts). Without the binding DIAG_DB they all answer 404.
// Events are written by a computer's own login and read by administrators only.
import { foldSql, searchWords } from "../paging";
import { asAdmin } from "../admins";
import type { DeviceCtx, UserCtx } from "../auth";
import { HttpError, auditStmt, bad, json, readJson, sha256hex } from "../util";
import { CODES, DETAIL_STEPS, STEPS, VERSION_RE, parseEvent, parseStep, type Event, type Step } from "./fields";
import {
  DETAIL_MS, MAX_EVENTS_PER_ACCOUNT_DAY, MAX_EVENTS_PER_DAY, MAX_POSTS_PER_DAY, MAX_STEPS_PER_ACCOUNT_DAY, MAX_STEPS_PER_DAY, MAX_VERSIONS_PER_DAY,
  choiceOf, choiceStmt, diagDB, levelOf, serverOn, whoIs, type Level,
} from "./store";

const MAX_BODY = 32 * 1024;
const MAX_STEP_BODY = 96 * 1024;
const MAX_BATCH = 50;

export async function need(env: Env): Promise<D1Database> {
  const db = await diagDB(env);
  if (!db) throw new HttpError(404, "not_found");
  return db;
}

export async function state(env: Env, db: D1Database, accountId: string): Promise<Response> {
  const c = await choiceOf(env, db, accountId);
  return json({
    server_on: await serverOn(db), choice: c.choice, answered: c.at, account: (await sha256hex("diag:" + accountId)).slice(0, 16),
    levels: true, level: levelOf(c), detail_until: c.until, detail_request: c.asked,
  });
}

/**
 * The account's answer: off, errors (a plain yes, as older programs say it) or detailed, which holds 7 days and can be
 * renewed. A no deletes what the account had sent. `decline` only answers an administrator's question with no.
 */
export async function choose(env: Env, req: Request, accountId: string): Promise<Response> {
  const db = await need(env);
  const body = await readJson(req, 1024);
  const forget = db.prepare("DELETE FROM diag_requests WHERE account_id = ?1").bind(accountId);
  if (body.decline === true) {
    await forget.run();
    return state(env, db, accountId);
  }
  if (typeof body.on !== "boolean") bad("invalid_choice");
  const detailed = body.on && body.detailed === true;
  const before = await choiceOf(env, db, accountId);
  await db.batch([
    choiceStmt(db, accountId, body.on, await whoIs(env, accountId), body.on && detailed !== !!before.until),
    detailed
      ? db.prepare("INSERT INTO diag_detail (account_id, until) VALUES (?1, ?2) ON CONFLICT (account_id) DO UPDATE SET until = ?2").bind(accountId, Date.now() + DETAIL_MS)
      : db.prepare("DELETE FROM diag_detail WHERE account_id = ?1").bind(accountId),
    forget,
    ...(body.on
      ? []
      : [db.prepare("DELETE FROM diag_events WHERE account_id = ?1").bind(accountId), db.prepare("DELETE FROM diag_steps WHERE account_id = ?1").bind(accountId)]),
  ]);
  return state(env, db, accountId);
}

/** The steps of the detailed level from one computer. */
export async function receiveSteps(env: Env, req: Request, dev: DeviceCtx): Promise<Response> {
  const db = await need(env);
  const choice = await choiceOf(env, db, dev.accountId);
  if (!(await serverOn(db)) || !choice.until) throw new HttpError(409, "diag_off");
  const body = await readJson(req, MAX_STEP_BODY);
  if (!Array.isArray(body.steps) || body.steps.length < 1 || body.steps.length > MAX_BATCH) bad("invalid_events");
  if (body.answered !== choice.at) throw new HttpError(409, "diag_off");
  const now = Date.now();
  const day = Math.floor(now / 86_400_000);
  const steps = body.steps.map((e) => parseStep(e, now)).filter((e): e is Step => e !== null);
  const used = await count(db, "s:" + dev.id, day, steps.length);
  if (!used || used.events > MAX_STEPS_PER_DAY || used.posts > MAX_POSTS_PER_DAY) throw new HttpError(429, "diag_limit");
  const account = await count(db, "s:account:" + dev.accountId, day, steps.length);
  if (!account || account.events > MAX_STEPS_PER_ACCOUNT_DAY) throw new HttpError(429, "diag_limit");
  if (steps.length) {
    await db.batch(
      steps.map((e) =>
        db
          .prepare(
            `INSERT OR IGNORE INTO diag_steps (account_id, device_id, received_at, at, version, step, result, code, browser, family, layer, run, seq, data, eid)
             SELECT ?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13, ?14, ?15
              WHERE EXISTS (SELECT 1 FROM diag_choices WHERE account_id = ?1 AND answer = 1 AND at = ?16)
                AND EXISTS (SELECT 1 FROM diag_detail WHERE account_id = ?1 AND until > ?3)
                AND NOT EXISTS (SELECT 1 FROM diag_meta WHERE k = 'server_on' AND v = '0')`,
          )
          .bind(dev.accountId, dev.id, now, e.at, e.version, e.step, e.result, e.code, e.browser, e.family, e.layer, e.run, e.seq, JSON.stringify(e.data), e.id, choice.at),
      ),
    );
    const still = await env.DB.prepare("SELECT 1 AS x FROM devices WHERE id = ?1 AND account_id = ?2 AND revoked_at IS NULL").bind(dev.id, dev.accountId).first();
    if (!still || (await choiceOf(env, db, dev.accountId)).at !== choice.at) {
      await db.prepare("DELETE FROM diag_steps WHERE device_id = ?1 AND received_at = ?2").bind(dev.id, now).run();
      throw new HttpError(409, "diag_off");
    }
  }
  return json({ stored: steps.length });
}

/** Counts towards a day's limit, in one statement, so that requests side by side cannot pass it together. */
async function count(db: D1Database, key: string, day: number, events: number): Promise<{ events: number; posts: number } | null> {
  return db
    .prepare(
      `INSERT INTO diag_usage (device_id, day, events, posts) VALUES (?1, ?2, ?3, 1)
       ON CONFLICT (device_id, day) DO UPDATE SET events = events + ?3, posts = posts + 1 RETURNING events, posts`,
    )
    .bind(key, day, events)
    .first<{ events: number; posts: number }>();
}

/** Drops what names more different versions than one computer can honestly have in a day. */
async function fewVersions(db: D1Database, deviceId: string, since: number, events: Event[]): Promise<Event[]> {
  const { results } = await db
    .prepare("SELECT DISTINCT version FROM diag_events WHERE device_id = ?1 AND received_at >= ?2 LIMIT ?3")
    .bind(deviceId, since, MAX_VERSIONS_PER_DAY)
    .all<{ version: string }>();
  const seen = new Set(results.map((r) => r.version));
  return events.filter((e) => seen.has(e.version) || (seen.size < MAX_VERSIONS_PER_DAY && !!seen.add(e.version)));
}

export async function receive(env: Env, req: Request, dev: DeviceCtx): Promise<Response> {
  const db = await need(env);
  const choice = await choiceOf(env, db, dev.accountId);
  if (!(await serverOn(db)) || choice.choice !== "on") throw new HttpError(409, "diag_off");
  const body = await readJson(req, MAX_BODY);
  if (!Array.isArray(body.events) || body.events.length < 1 || body.events.length > MAX_BATCH) bad("invalid_events");
  // collected under another yes than the one that holds now (a no in between): not kept
  if (body.answered !== choice.at) throw new HttpError(409, "diag_off");
  const now = Date.now();
  const day = Math.floor(now / 86_400_000);
  const parsed = body.events.map((e) => parseEvent(e, now)).filter((e): e is Event => e !== null);
  const used = await count(db, dev.id, day, parsed.length);
  if (!used || used.events > MAX_EVENTS_PER_DAY || used.posts > MAX_POSTS_PER_DAY) throw new HttpError(429, "diag_limit");
  const account = await count(db, "account:" + dev.accountId, day, parsed.length);
  if (!account || account.events > MAX_EVENTS_PER_ACCOUNT_DAY) throw new HttpError(429, "diag_limit");
  const events = await fewVersions(db, dev.id, day * 86_400_000, parsed);
  if (events.length) {
    // the answer and the switch are looked at again by the statements that store: a no cannot slip in between
    await db.batch(
      events.map((e) =>
        db
          .prepare(
            `INSERT OR IGNORE INTO diag_events (account_id, device_id, received_at, at, version, os, os_version, arch, browser, step, code, kind, count, duration_ms, files, bytes, memory_mb, eid)
             SELECT ?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13, ?14, ?15, ?16, ?17, ?18
              WHERE EXISTS (SELECT 1 FROM diag_choices WHERE account_id = ?1 AND answer = 1 AND at = ?19)
                AND NOT EXISTS (SELECT 1 FROM diag_meta WHERE k = 'server_on' AND v = '0')`,
          )
          .bind(dev.accountId, dev.id, now, e.at, e.version, e.os, e.os_version, e.arch, e.browser, e.step, e.code, e.kind, e.count, e.duration_ms, e.files, e.bytes, e.memory_mb, e.id, choice.at),
      ),
    );
    // the computer and the account are in the other database: looked at after storing, and taken back if they went
    const still = await env.DB.prepare("SELECT 1 AS x FROM devices WHERE id = ?1 AND account_id = ?2 AND revoked_at IS NULL").bind(dev.id, dev.accountId).first();
    if (!still || (await choiceOf(env, db, dev.accountId)).at !== choice.at) {
      await db.prepare("DELETE FROM diag_events WHERE device_id = ?1 AND received_at = ?2").bind(dev.id, now).run();
      throw new HttpError(409, "diag_off");
    }
  }
  return json({ stored: events.length });
}

/** Versions shown per group; the rest are counted. */
const SHOWN_VERSIONS = 20;

interface AccountLevel {
  id: string;
  name: string;
  email: string;
  level: Level;
  until: number;
  asked: number;
}

/** Every account with its level, as choiceOf sees it: an answer given before its addresses changed does not count. */
async function accountLevels(env: Env, db: D1Database): Promise<AccountLevel[]> {
  const [accounts, emails] = await env.DB.batch<Record<string, unknown>>([
    env.DB.prepare("SELECT id, name FROM accounts ORDER BY name LIMIT 1000"),
    env.DB.prepare("SELECT account_id, email FROM identities ORDER BY email"),
  ]);
  const [choices, details, requests] = await db.batch<Record<string, unknown>>([
    db.prepare("SELECT account_id, answer, who FROM diag_choices"),
    db.prepare("SELECT account_id, until FROM diag_detail WHERE until > ?1").bind(Date.now()),
    db.prepare("SELECT account_id, at FROM diag_requests"),
  ]);
  const by = (rows: Record<string, unknown>[]) => new Map(rows.map((r) => [r.account_id as string, r]));
  const chosen = by(choices!.results);
  const until = by(details!.results);
  const asked = by(requests!.results);
  const of = new Map<string, string[]>();
  for (const r of emails!.results) of.set(r.account_id as string, [...(of.get(r.account_id as string) ?? []), r.email as string]);
  return Promise.all(
    accounts!.results.map(async (a) => {
      const id = a.id as string;
      const c = chosen.get(id);
      const list = of.get(id) ?? [];
      const counts = !!c && c.who === (await sha256hex("diag-who:" + id + "\n" + list.join("\n")));
      const u = counts && c.answer === 1 ? Number(until.get(id)?.until ?? 0) : 0;
      const level: Level = !counts ? "" : c.answer !== 1 ? "off" : u ? "detailed" : "errors";
      return { id, name: (a.name as string) ?? "", email: list[0] ?? "", level, until: u, asked: Number(asked.get(id)?.at ?? 0) };
    }),
  );
}

/** An administrator asks a person for the detailed level, or takes the question back. Only the person switches it on. */
export async function adminRequest(env: Env, req: Request, actor: UserCtx, me: string): Promise<Response> {
  const db = await need(env);
  const body = await readJson(req, 1024);
  if (typeof body.account_id !== "string" || typeof body.ask !== "boolean") bad("invalid_choice");
  const id = body.account_id as string;
  if (id === me) bad("own_account");
  if (!(await env.DB.prepare("SELECT 1 AS x FROM accounts WHERE id = ?1").bind(id).first())) throw new HttpError(404, "not_found");
  await asAdmin(env, actor, [auditStmt(env, actor.email, body.ask ? "diag.ask" : "diag.unask", id)]);
  await (body.ask
    ? db.prepare("INSERT INTO diag_requests (account_id, at) VALUES (?1, ?2) ON CONFLICT (account_id) DO UPDATE SET at = ?2").bind(id, Date.now())
    : db.prepare("DELETE FROM diag_requests WHERE account_id = ?1").bind(id)
  ).run();
  return json({ asked: body.ask });
}

/** Administrators: the groups by step and code, then the single events; names are looked up here, not stored. */
export async function adminView(env: Env, url: URL, me: string): Promise<Response> {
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
  filter("account", "account_id", (v) => /^[0-9A-HJKMNP-TV-Z]{26}$/.test(v));
  filter("code", "code", (v) => CODES.includes(v));
  filter("step", "step", (v) => STEPS.includes(v) || DETAIL_STEPS.includes(v));
  const since = url.searchParams.get("since"); // minutes
  if (since) {
    if (!/^\d{1,6}$/.test(since)) bad("invalid_filter");
    binds.push(Date.now() - Number(since) * 60_000);
    where.push(`at >= ?${binds.length}`);
  }
  const accounts = await accountLevels(env, db);
  const level = url.searchParams.get("level");
  if (level) {
    if (!["off", "errors", "detailed"].includes(level)) bad("invalid_filter");
    binds.push(JSON.stringify(accounts.filter((a) => a.level === level).map((a) => a.id)));
    where.push(`account_id IN (SELECT value FROM json_each(?${binds.length}))`);
  }
  // by computer or person: the names are in the other database, so the computers that match are looked up there first
  const words = searchWords(url.searchParams.get("q")?.slice(0, 100) ?? "");
  if (words.length) {
    const hay = foldSql("d.name || char(10) || coalesce(a.name, '') || char(10) || coalesce((SELECT group_concat(email, char(10)) FROM identities WHERE account_id = d.account_id), '')");
    const { results } = await env.DB.prepare(
      `SELECT d.id AS id FROM devices d LEFT JOIN accounts a ON a.id = d.account_id WHERE ${words.map((_, i) => `instr(${hay}, ?${i + 1}) > 0`).join(" AND ")} LIMIT 5000`,
    )
      .bind(...words)
      .all<{ id: string }>();
    binds.push(JSON.stringify(results.map((r) => r.id)));
    where.push(`device_id IN (SELECT value FROM json_each(?${binds.length}))`);
  }
  const w = where.length ? "WHERE " + where.join(" AND ") : "";
  const [groups, shown, events, devices, versions, steps] = await db.batch<Record<string, unknown>>([
    db
      .prepare(
        `SELECT step, code, COUNT(DISTINCT device_id) AS computers, SUM(count) AS count, COUNT(DISTINCT version) AS version_count,
                MIN(at) AS first, MAX(at) AS last FROM diag_events ${w} GROUP BY step, code ORDER BY last DESC`,
      )
      .bind(...binds),
    // never all of them in one text: many different ones would be more than the database returns
    db
      .prepare(
        `SELECT step, code, version FROM (
           SELECT step, code, version, ROW_NUMBER() OVER (PARTITION BY step, code ORDER BY version DESC) AS n
             FROM (SELECT DISTINCT step, code, version FROM diag_events ${w})
         ) WHERE n <= ${SHOWN_VERSIONS}`,
      )
      .bind(...binds),
    db
      .prepare(
        `SELECT device_id, at, version, os, os_version, arch, browser, step, code, kind, count, duration_ms, files, bytes, memory_mb
           FROM diag_events ${w} ORDER BY at DESC, id DESC LIMIT 200`,
      )
      .bind(...binds),
    db.prepare("SELECT DISTINCT device_id FROM diag_events UNION SELECT DISTINCT device_id FROM diag_steps LIMIT 1000"),
    db.prepare("SELECT DISTINCT version FROM diag_events UNION SELECT DISTINCT version FROM diag_steps ORDER BY version DESC LIMIT 200"),
    db
      .prepare(
        `SELECT device_id, at, version, step, result, code, browser, family, layer, run, seq, data FROM diag_steps ${w}
          ORDER BY at DESC, run, seq DESC LIMIT 200`,
      )
      .bind(...binds),
  ]);
  const listed = devices!.results.map((r) => r.device_id as string);
  // the computers of the events shown too, however many there are
  const ids = [...new Set([...listed, ...events!.results.map((e) => e.device_id as string), ...steps!.results.map((e) => e.device_id as string)])];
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
    groups: groups!.results.map((g) => ({ ...g, versions: shown!.results.filter((v) => v.step === g.step && v.code === g.code).map((v) => v.version) })),
    events: events!.results.map((e) => ({ ...e, computer: who(e.device_id as string).name, account: who(e.device_id as string).account })),
    computers: listed.map((id) => ({ id, ...who(id) })),
    versions: versions!.results.map((r) => r.version),
    steps: steps!.results.map(({ data, ...e }) => ({ ...(JSON.parse(data as string) as object), ...e, computer: who(e.device_id as string).name, account: who(e.device_id as string).account })),
    accounts: accounts
      .filter((a) => (!level || a.level === level) && words.every((x) => `${a.name}\n${a.email}`.toLowerCase().includes(x)))
      .map((a) => ({ ...a, me: a.id === me })),
  });
}

export async function adminSwitch(env: Env, req: Request, actor: UserCtx): Promise<Response> {
  const db = await need(env);
  const body = await readJson(req, 1024);
  if (typeof body.on !== "boolean") bad("invalid_choice");
  // the line first: when it cannot be written, nothing is switched and the error is true. It is also where the rights are
  // looked at: the switch is in the other database, so it cannot be in the same batch
  await asAdmin(env, actor, [auditStmt(env, actor.email, body.on ? "diag.on" : "diag.off", null)]);
  await db.prepare("INSERT INTO diag_meta (k, v) VALUES ('server_on', ?1) ON CONFLICT (k) DO UPDATE SET v = ?1").bind(body.on ? "1" : "0").run();
  return json({ server_on: body.on });
}
