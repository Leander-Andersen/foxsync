## 15. Self-applying D1 migrations (2026-12-02)

- The Worker applies its own schema (`worker/src/schema.ts`), so a deployer never runs `wrangler d1 migrations apply`. The files in
  `worker/migrations/` are bundled as text (wrangler `[[rules]]` for `**/*.sql`, a matching vite plugin in `vitest.config.ts`) and listed in
  `src/migrations.ts`; a node test fails when a file is missing from the list. `src/sqlsplit.ts` splits a file into statements (comments,
  quoted strings, trigger bodies).
- Tracking uses wrangler's own `d1_migrations` table (same layout, name = file name), so manual and automatic paths agree in either order.
- `ensureSchema(env)` is memoised per isolate and runs first in `fetch` for everything except `/install.sh`, `/policy`, `/agent/*` and the
  static `/app/` files, and in `scheduled`. Per missing file, ONE `DB.batch()` (a transaction) starts with `INSERT INTO d1_migrations(name)`;
  UNIQUE makes a concurrent isolate's attempt roll back whole, then it re-reads and carries on. Any other failure drops the memo (next request
  retries), is logged with `console.error` (no SQL, no request data) and answers 503 `schema_migration_failed`.
- Migration discipline: forward-only, additive, never edit a shipped file; the previous Worker version must run on the new schema, so a
  breaking change is split over two releases. Restores go through D1 Time Travel (30 days), not down-migrations.
- Wrangler auto-provisioning (checked in wrangler 4.124 source): a D1 binding without `database_id` is created on deploy, but only with a
  name (no jurisdiction field exists on the D1 binding, nothing is sent), so it could land outside the EU: keep `d1 create --jurisdiction eu`
  + `database_id`. An R2 binding with `bucket_name` + `jurisdiction = "eu"` IS created in the EU on deploy if missing.

