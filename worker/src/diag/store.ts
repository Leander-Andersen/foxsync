// The module's own database (binding DIAG_DB): the choices per account, the administrator's switch and the events.
// Nothing of it is in the main database. It creates and upgrades its own tables, only ever adding.

export const KEEP_MS = 14 * 86_400_000;
/** Per computer and UTC day. */
export const MAX_EVENTS_PER_DAY = 500;
export const MAX_POSTS_PER_DAY = 300;

// one list of statements per version; a later version is appended and only adds
const VERSIONS: string[][] = [
  [
    "CREATE TABLE IF NOT EXISTS diag_choices (account_id TEXT PRIMARY KEY, answer INTEGER NOT NULL, at INTEGER NOT NULL)",
    `CREATE TABLE IF NOT EXISTS diag_events (id INTEGER PRIMARY KEY AUTOINCREMENT, account_id TEXT NOT NULL, device_id TEXT NOT NULL,
      received_at INTEGER NOT NULL, at INTEGER NOT NULL, version TEXT NOT NULL, os TEXT NOT NULL, os_version TEXT NOT NULL, arch TEXT NOT NULL,
      browser TEXT NOT NULL, step TEXT NOT NULL, code TEXT NOT NULL, kind TEXT NOT NULL, count INTEGER NOT NULL, duration_ms INTEGER NOT NULL,
      files INTEGER NOT NULL, bytes INTEGER NOT NULL, memory_mb INTEGER NOT NULL)`,
    "CREATE INDEX IF NOT EXISTS diag_events_account ON diag_events (account_id)",
    "CREATE INDEX IF NOT EXISTS diag_events_device ON diag_events (device_id)",
    "CREATE INDEX IF NOT EXISTS diag_events_received ON diag_events (received_at)",
    "CREATE TABLE IF NOT EXISTS diag_usage (device_id TEXT NOT NULL, day INTEGER NOT NULL, events INTEGER NOT NULL, posts INTEGER NOT NULL, PRIMARY KEY (device_id, day))",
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
  let p = ready.get(db);
  if (!p) {
    p = upgrade(db).catch((e) => {
      ready.delete(db);
      throw e;
    });
    ready.set(db, p);
  }
  await p;
  return db;
}

/** The administrator's switch for the whole server; on until it is turned off. */
export async function serverOn(db: D1Database): Promise<boolean> {
  return (await db.prepare("SELECT v FROM diag_meta WHERE k = 'server_on'").first<{ v: string }>())?.v !== "0";
}

export async function choiceOf(db: D1Database, accountId: string): Promise<"on" | "off" | null> {
  const r = await db.prepare("SELECT answer FROM diag_choices WHERE account_id = ?1").bind(accountId).first<{ answer: number }>();
  return r ? (r.answer === 1 ? "on" : "off") : null;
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

/** An account deleted for good: its events and its answer. */
export function forgetAccount(env: Env, accountId: string): Promise<void> {
  return quietly(env, "forgetAccount", (db) =>
    db.batch([db.prepare("DELETE FROM diag_events WHERE account_id = ?1").bind(accountId), db.prepare("DELETE FROM diag_choices WHERE account_id = ?1").bind(accountId)]),
  );
}

/** A removed computer: its events. */
export function forgetDevice(env: Env, deviceId: string): Promise<void> {
  return quietly(env, "forgetDevice", (db) =>
    db.batch([db.prepare("DELETE FROM diag_events WHERE device_id = ?1").bind(deviceId), db.prepare("DELETE FROM diag_usage WHERE device_id = ?1").bind(deviceId)]),
  );
}

/** Accounts merged: the events move along; the answer stays only when both had given the same, else it is asked again. */
export function mergeAccounts(env: Env, target: string, source: string): Promise<void> {
  return quietly(env, "mergeAccounts", async (db) => {
    const same = (await choiceOf(db, target)) === (await choiceOf(db, source));
    await db.batch([
      db.prepare("UPDATE diag_events SET account_id = ?1 WHERE account_id = ?2").bind(target, source),
      db.prepare("DELETE FROM diag_choices WHERE account_id = ?1").bind(source),
      ...(same ? [] : [db.prepare("DELETE FROM diag_choices WHERE account_id = ?1").bind(target)]),
    ]);
  });
}

/** The nightly run: events older than 14 days go. */
export async function cleanup(env: Env, now = Date.now()): Promise<void> {
  const db = await diagDB(env);
  if (!db) return;
  await db.batch([
    db.prepare("DELETE FROM diag_events WHERE received_at < ?1").bind(now - KEEP_MS),
    db.prepare("DELETE FROM diag_usage WHERE day < ?1").bind(Math.floor(now / 86_400_000) - 1),
  ]);
}
