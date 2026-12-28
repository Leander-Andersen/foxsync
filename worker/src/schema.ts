import { MIGRATIONS, statementsOf, type Migration } from "./migrations";
import { HttpError } from "./util";

/**
 * Self-applying D1 migrations. Uses wrangler's own tracking table (same layout, same names: the file names),
 * so `wrangler d1 migrations apply` and this code agree about what has been applied, in either order.
 */
const TRACK = `CREATE TABLE IF NOT EXISTS d1_migrations (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  name       TEXT UNIQUE,
  applied_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP NOT NULL
)`;

const isUnique = (e: unknown) => e instanceof Error && /UNIQUE constraint failed/i.test(e.message + String((e as { cause?: unknown }).cause ?? ""));

/**
 * Apply every missing migration. Each file is ONE batch (a D1 batch is a transaction) whose first statement
 * records the file name: when another isolate got there first the UNIQUE constraint fails and the whole batch
 * rolls back, so a file is never applied twice.
 */
export async function runMigrations(db: D1Database, migrations: Migration[] = MIGRATIONS): Promise<void> {
  await db.prepare(TRACK).run();
  for (let attempt = 0; ; attempt++) {
    const done = new Set((await db.prepare("SELECT name FROM d1_migrations").all<{ name: string }>()).results.map((r) => r.name));
    const todo = migrations.filter((m) => !done.has(m.name));
    if (todo.length === 0) return;
    const m = todo[0]!;
    try {
      await db.batch([
        db.prepare("INSERT INTO d1_migrations (name) VALUES (?)").bind(m.name),
        ...statementsOf(m).map((s) => db.prepare(s)),
      ]);
    } catch (e) {
      // lost the race to another isolate: re-read and carry on (bounded, so a real bug cannot spin)
      if (isUnique(e) && attempt < migrations.length * 3) continue;
      throw e;
    }
  }
}

/** Nearly always nothing is new: one read says so. Anything else (no table yet, a file missing) goes the whole way. */
async function migrate(db: D1Database): Promise<void> {
  const done = await db
    .prepare("SELECT name FROM d1_migrations")
    .all<{ name: string }>()
    .then((r) => new Set(r.results.map((x) => x.name)))
    .catch(() => null);
  if (!done || MIGRATIONS.some((m) => !done.has(m.name))) await runMigrations(db);
}

let memo: Promise<void> | null = null;

/** Runs once per isolate; a failure is not remembered, so the next request retries. */
export function ensureSchema(env: Env): Promise<void> {
  memo ??= migrate(env.DB).catch((e) => {
    memo = null;
    console.error("schema_migration_failed", e instanceof Error ? e.name + ": " + e.message.slice(0, 300) : typeof e);
    throw new HttpError(503, "schema_migration_failed");
  });
  return memo;
}

/** Tests only. */
export function resetSchemaMemo(): void {
  memo = null;
}
