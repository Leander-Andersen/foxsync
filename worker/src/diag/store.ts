// The module's own database (binding DIAG_DB): the choices per account, the administrator's switch and the events.
// Nothing of it is in the main database. It creates and upgrades its own tables, only ever adding.
import { raw } from "../meter";
import { sha256hex } from "../util";

export const KEEP_MS = 14 * 86_400_000;
/** Per computer and UTC day. */
export const MAX_EVENTS_PER_DAY = 500;
export const MAX_POSTS_PER_DAY = 300;
/** Per account and UTC day, over all its computers. */
export const MAX_EVENTS_PER_ACCOUNT_DAY = 2000;
/** Different versions one computer may name in a day: its own, and a few older ones still waiting after updates. */
export const MAX_VERSIONS_PER_DAY = 5;
/** Steps of the detailed level, in their own table with their own limits, so that they never crowd out an error. */
export const MAX_STEPS_PER_DAY = 1000;
export const MAX_STEPS_PER_ACCOUNT_DAY = 3000;
/** How long the detailed level holds before it goes back to errors only. */
export const DETAIL_MS = 7 * 86_400_000;

// one list of statements per version; a later version is appended and only adds
const VERSIONS: string[][] = [
  [
    // at: the mark of the answer (unix ms, never the same twice); who: whose answer it is (see whoIs)
    "CREATE TABLE IF NOT EXISTS diag_choices (account_id TEXT PRIMARY KEY, answer INTEGER NOT NULL, at INTEGER NOT NULL, who TEXT NOT NULL DEFAULT '')",
    `CREATE TABLE IF NOT EXISTS diag_events (id INTEGER PRIMARY KEY AUTOINCREMENT, account_id TEXT NOT NULL, device_id TEXT NOT NULL,
      received_at INTEGER NOT NULL, at INTEGER NOT NULL, version TEXT NOT NULL, os TEXT NOT NULL, os_version TEXT NOT NULL, arch TEXT NOT NULL,
      browser TEXT NOT NULL, step TEXT NOT NULL, code TEXT NOT NULL, kind TEXT NOT NULL, count INTEGER NOT NULL, duration_ms INTEGER NOT NULL,
      files INTEGER NOT NULL, bytes INTEGER NOT NULL, memory_mb INTEGER NOT NULL, eid INTEGER NOT NULL DEFAULT 0)`,
    // a report sent twice is kept once
    "CREATE UNIQUE INDEX IF NOT EXISTS diag_events_eid ON diag_events (device_id, eid) WHERE eid > 0",
    "CREATE INDEX IF NOT EXISTS diag_events_account ON diag_events (account_id)",
    "CREATE INDEX IF NOT EXISTS diag_events_device ON diag_events (device_id)",
    "CREATE INDEX IF NOT EXISTS diag_events_received ON diag_events (received_at)",
    "CREATE TABLE IF NOT EXISTS diag_usage (device_id TEXT NOT NULL, day INTEGER NOT NULL, events INTEGER NOT NULL, posts INTEGER NOT NULL, PRIMARY KEY (device_id, day))",
  ],
  // the three levels: a row in diag_detail makes a yes "detailed" until then; diag_requests is an administrator's question
  [
    "CREATE TABLE IF NOT EXISTS diag_detail (account_id TEXT PRIMARY KEY, until INTEGER NOT NULL)",
    "CREATE TABLE IF NOT EXISTS diag_requests (account_id TEXT PRIMARY KEY, at INTEGER NOT NULL)",
    `CREATE TABLE IF NOT EXISTS diag_steps (id INTEGER PRIMARY KEY AUTOINCREMENT, account_id TEXT NOT NULL, device_id TEXT NOT NULL,
      received_at INTEGER NOT NULL, at INTEGER NOT NULL, version TEXT NOT NULL, step TEXT NOT NULL, result TEXT NOT NULL, code TEXT NOT NULL,
      browser TEXT NOT NULL, family TEXT NOT NULL, layer TEXT NOT NULL, run INTEGER NOT NULL, seq INTEGER NOT NULL, data TEXT NOT NULL, eid INTEGER NOT NULL DEFAULT 0)`,
    "CREATE UNIQUE INDEX IF NOT EXISTS diag_steps_eid ON diag_steps (device_id, eid) WHERE eid > 0",
    "CREATE INDEX IF NOT EXISTS diag_steps_account ON diag_steps (account_id)",
    "CREATE INDEX IF NOT EXISTS diag_steps_device ON diag_steps (device_id, at)",
    "CREATE INDEX IF NOT EXISTS diag_steps_received ON diag_steps (received_at)",
  ],
];

const ready = new WeakMap<D1Database, Promise<void>>();

async function upgrade(db: D1Database): Promise<void> {
  await db.prepare("CREATE TABLE IF NOT EXISTS diag_meta (k TEXT PRIMARY KEY, v TEXT NOT NULL)").run();
  const have = Number((await db.prepare("SELECT v FROM diag_meta WHERE k = 'schema'").first<{ v: string }>())?.v ?? 0);
  for (let i = have; i < VERSIONS.length; i++) {
    // IF NOT EXISTS throughout: two isolates doing this at once do no harm
    await db.batch([
      ...VERSIONS[i]!.map((s) => db.prepare(s)),
      db.prepare("INSERT INTO diag_meta (k, v) VALUES ('schema', ?1) ON CONFLICT (k) DO UPDATE SET v = ?1").bind(String(i + 1)),
    ]);
  }
}

/** The module's database with its tables, or null when the deployment has none. */
export async function diagDB(env: Env): Promise<D1Database | null> {
  const db = env.DIAG_DB;
  if (!db) return null;
  let p = ready.get(raw(db));
  if (!p) {
    p = upgrade(db).catch((e) => {
      ready.delete(raw(db));
      throw e;
    });
    ready.set(raw(db), p);
  }
  await p;
  return db;
}

/** The administrator's switch for the whole server; on until it is turned off. */
export async function serverOn(db: D1Database): Promise<boolean> {
  return (await db.prepare("SELECT v FROM diag_meta WHERE k = 'server_on'").first<{ v: string }>())?.v !== "0";
}

/**
 * Who an account's answer is from: its sign-in addresses, which are in the main database. Merging accounts changes
 * them, so an answer given before a merge stops counting at the very moment of the merge, also when this module's
 * database cannot be told: then nobody sends until somebody answers again.
 */
export async function whoIs(env: Env, accountId: string): Promise<string> {
  const { results } = await env.DB.prepare("SELECT email FROM identities WHERE account_id = ?1 ORDER BY email").bind(accountId).all<{ email: string }>();
  return sha256hex("diag-who:" + accountId + "\n" + results.map((r) => r.email).join("\n"));
}

export interface Choice {
  choice: "on" | "off" | null;
  /** the mark of the answer; 0 without one */
  at: number;
  /** "detailed" holds until then; 0 when it does not */
  until: number;
  /** when an administrator asked for "detailed"; 0 when nothing is asked */
  asked: number;
}

export type Level = "off" | "errors" | "detailed" | "";
export const levelOf = (c: Choice): Level => (c.choice === "off" ? "off" : c.choice === "on" ? (c.until ? "detailed" : "errors") : "");

export async function choiceOf(env: Env, db: D1Database, accountId: string): Promise<Choice> {
  const [rows, detail, request] = await db.batch<Record<string, unknown>>([
    db.prepare("SELECT answer, at, who FROM diag_choices WHERE account_id = ?1").bind(accountId),
    db.prepare("SELECT until FROM diag_detail WHERE account_id = ?1 AND until > ?2").bind(accountId, Date.now()),
    db.prepare("SELECT at FROM diag_requests WHERE account_id = ?1").bind(accountId),
  ]);
  const asked = Number(request!.results[0]?.at ?? 0);
  const r = rows!.results[0] as { answer: number; at: number; who: string } | undefined;
  if (!r || r.who !== (await whoIs(env, accountId))) return { choice: null, at: 0, until: 0, asked };
  const on = r.answer === 1;
  return { choice: on ? "on" : "off", at: r.at, until: on ? Number(detail!.results[0]?.until ?? 0) : 0, asked };
}

/** Stores an answer. The same answer given again keeps its mark, unless the level changes with it. */
export function choiceStmt(db: D1Database, accountId: string, on: boolean, who: string, newLevel = false): D1PreparedStatement {
  return db
    .prepare(
      `INSERT INTO diag_choices (account_id, answer, at, who) VALUES (?1, ?2, ?3, ?4) ON CONFLICT (account_id) DO UPDATE SET
         at = CASE WHEN answer = ?2 AND who = ?4 AND ?5 = 0 THEN at ELSE MAX(?3, at + 1) END, answer = ?2, who = ?4`,
    )
    .bind(accountId, on ? 1 : 0, Date.now(), who, newLevel ? 1 : 0);
}

// ---- what the rest of the Worker calls when an account or a computer goes (nothing to do without the module) ----

async function quietly(env: Env, what: string, fn: (db: D1Database) => Promise<unknown>): Promise<void> {
  try {
    const db = await diagDB(env);
    if (db) await fn(db);
  } catch (e) {
    // never fails the removal itself; the events go after 14 days anyway
    console.error(`diag ${what} failed`, e instanceof Error ? e.name : typeof e);
  }
}

/**
 * An account deleted for good: its events, answers and day counts, also under `accounts` (merged into it earlier) and
 * `devices` (its computers). Unlike the others it fails when it cannot: the deletion tries again (accountDelete.ts).
 */
export async function forgetAccount(env: Env, accountId: string, also: { accounts?: string[]; devices?: string[] } = {}): Promise<void> {
  const db = await diagDB(env);
  if (!db) return;
  const accounts = JSON.stringify([accountId, ...(also.accounts ?? [])]);
  const devices = JSON.stringify(also.devices ?? []);
  const list = (i: number) => `IN (SELECT value FROM json_each(?${i}))`;
  await db.batch([
    db.prepare(`DELETE FROM diag_events WHERE account_id ${list(1)} OR device_id ${list(2)}`).bind(accounts, devices),
    db.prepare(`DELETE FROM diag_choices WHERE account_id ${list(1)}`).bind(accounts),
    db.prepare(`DELETE FROM diag_steps WHERE account_id ${list(1)} OR device_id ${list(2)}`).bind(accounts, devices),
    db.prepare(`DELETE FROM diag_detail WHERE account_id ${list(1)}`).bind(accounts),
    db.prepare(`DELETE FROM diag_requests WHERE account_id ${list(1)}`).bind(accounts),
    db
      .prepare(
        `DELETE FROM diag_usage WHERE device_id IN (SELECT 'account:' || value FROM json_each(?1) UNION SELECT 's:account:' || value FROM json_each(?1))
           OR device_id IN (SELECT value FROM json_each(?2) UNION SELECT 's:' || value FROM json_each(?2))`,
      )
      .bind(accounts, devices),
  ]);
}

/** A removed computer: its events. */
export function forgetDevice(env: Env, deviceId: string): Promise<void> {
  return quietly(env, "forgetDevice", (db) =>
    db.batch([
      db.prepare("DELETE FROM diag_events WHERE device_id = ?1").bind(deviceId),
      db.prepare("DELETE FROM diag_steps WHERE device_id = ?1").bind(deviceId),
      db.prepare("DELETE FROM diag_usage WHERE device_id IN (?1, 's:' || ?1)").bind(deviceId),
    ]),
  );
}

export interface BeforeMerge {
  target: Choice["choice"];
  source: Choice["choice"];
  at: number;
}

/** What both accounts had answered, read before they are merged; null when that cannot be read. */
export async function beforeMerge(env: Env, target: string, source: string): Promise<BeforeMerge | null> {
  let out: BeforeMerge | null = null;
  await quietly(env, "beforeMerge", async (db) => {
    const at = Date.now();
    out = { target: (await choiceOf(env, db, target)).choice, source: (await choiceOf(env, db, source)).choice, at };
  });
  return out;
}

/**
 * Accounts merged: on only if both said yes, and then the events move along; one no is a no; else it is asked again.
 * Without a yes of both the events of both go. Never fails the merge: what cannot be done here leaves the old answer
 * not counting (whoIs).
 */
export function mergeAccounts(env: Env, target: string, source: string, before: BeforeMerge | null): Promise<void> {
  if (!before) return Promise.resolve();
  return quietly(env, "mergeAccounts", async (db) => {
    const both = [before.target, before.source];
    const result = both.includes("off") ? "off" : both.every((c) => c === "on") ? "on" : null;
    const who = await whoIs(env, target);
    await db.batch([
      result === "on"
        ? db.prepare("UPDATE diag_events SET account_id = ?1 WHERE account_id = ?2").bind(target, source)
        : db.prepare("DELETE FROM diag_events WHERE account_id IN (?1, ?2)").bind(target, source),
      result === "on"
        ? db.prepare("UPDATE diag_steps SET account_id = ?1 WHERE account_id = ?2").bind(target, source)
        : db.prepare("DELETE FROM diag_steps WHERE account_id IN (?1, ?2)").bind(target, source),
      // the detailed level was each account's own choice: it is chosen again
      db.prepare("DELETE FROM diag_detail WHERE account_id IN (?1, ?2)").bind(target, source),
      db.prepare("DELETE FROM diag_requests WHERE account_id = ?1").bind(source),
      db.prepare("DELETE FROM diag_choices WHERE account_id = ?1").bind(source),
      // an answer given since the merge stands
      result === null
        ? db.prepare("DELETE FROM diag_choices WHERE account_id = ?1 AND at < ?2").bind(target, before.at)
        : db
            .prepare(
              `INSERT INTO diag_choices (account_id, answer, at, who) VALUES (?1, ?2, ?3, ?4) ON CONFLICT (account_id) DO UPDATE SET
                 at = CASE WHEN answer = ?2 THEN at ELSE MAX(?3, at + 1) END, answer = ?2, who = ?4 WHERE at < ?3`,
            )
            .bind(target, result === "on" ? 1 : 0, before.at, who),
    ]);
  });
}

/** The nightly run: events older than 14 days go. */
export async function cleanup(env: Env, now = Date.now()): Promise<void> {
  const db = await diagDB(env);
  if (!db) return;
  await db.batch([
    db.prepare("DELETE FROM diag_events WHERE received_at < ?1").bind(now - KEEP_MS),
    db.prepare("DELETE FROM diag_steps WHERE received_at < ?1").bind(now - KEEP_MS),
    db.prepare("DELETE FROM diag_detail WHERE until < ?1").bind(now),
    db.prepare("DELETE FROM diag_usage WHERE day < ?1").bind(Math.floor(now / 86_400_000) - 1),
  ]);
}
