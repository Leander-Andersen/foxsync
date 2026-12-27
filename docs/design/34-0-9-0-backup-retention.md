## 34. 0.9.0 backup retention

Proxmox-style retention replaces the fixed policy (keep every snapshot 30 days, then one per day for 365 days) that kept
227 snapshots in two days. The global administrator sets the rules and the storage limit in the web app; the nightly cron
applies them. Worker migration `0012_retention.sql`.

### 34.1 Rules

Six rules, each a whole number 0 to 1000, 0 = off: `keep_last`, `keep_hourly`, `keep_daily`, `keep_weekly`,
`keep_monthly`, `keep_yearly`. They are applied per snapshot group, one group per profile and layer (the key the old
pruning used too), with Proxmox Backup Server semantics (`mark_selections` in `pbs-datastore`):

1. `keep_last` keeps the N newest snapshots.
2. For hourly, daily, weekly, monthly, yearly, in that order: walk the group newest to oldest and keep the newest
   snapshot of each period not yet covered, until N periods are kept. A snapshot kept by an earlier rule covers its period
   for the later rules without using up their count. A snapshot an earlier rule discarded stays discarded.
3. Periods are UTC: hour `YYYY/MM/DD/HH`, day, ISO week (the year of the week's Thursday), month, year.

On top of PBS: a layer head and the newest snapshot of a group are never pruned, and when every rule is off nothing is
pruned. Defaults for a new environment: last 10, hourly 24, daily 14, weekly 8, monthly 12, yearly 2, limit 20 GiB.
`worker/src/retention.ts` holds the evaluator as pure code (`selectKeep(snapshots, rules, now)`), tested in
`test/node/retention.test.ts`. The legacy `retention.keep_all_days` / `keep_daily_days` of `policy/default.json` stay in
the file because agents parse it, but the Worker no longer reads them.

### 34.2 Storage limit: whichever kicks in first

The limit is `accounts.quota_bytes` (the per-account override from section 32) or, when that is NULL, the environment
default `retention_settings.storage_limit_bytes` (built-in 20 GiB); 100 MiB to 10 TiB. The upload gate
(`quota_exceeded`) uses the same effective limit. The daily cron, per account:

1. runs the retention rules;
2. if `used_bytes` is still over the limit, removes the oldest prunable snapshots across the whole account (not a head,
   not the newest of its group, oldest first) until the bytes actually freed bring it under the limit.

Bytes freed = blobs and manifests no surviving snapshot references. `planAccount` computes this without touching the
database: it walks the reference forest of section 33 once (iteratively; chains are thousands deep) and records for every
blob the highest removal rank among the survivors that reference it. Removing the k oldest prunable snapshots frees
exactly the blobs whose rank is below k, so the limit step is a prefix sum and a chunk shared by several snapshots is
counted once. Removal itself is `foldAndDelete` (section 33.2), so the delta rows of the survivors stay correct; nothing
deletes blobs directly, `gcBlobs` collects what became unreferenced (after its 24 h grace). The cron runs
`reconcileQuotas` before pruning so the plan starts from the true byte count. If the heads alone exceed the limit the
cron stops at them and the upload refusal stays in force. A snapshot whose removal frees nothing is still removed when it
is older than one that does; it is not skipped. Blobs shared between accounts are not modelled (blobs are content hashes
of per-account encrypted data, so this does not occur in practice).

### 34.3 Configuration (admin only)

D1: `retention_settings` (one row, id = 1; no row = built-in defaults), `account_retention` (one row per overriding
account, every rule nullable: NULL = inherit that rule, 0 = off for the account), `usage_daily`. Routes, all
`scope: admin` (Cloudflare Access plus the admin check):

| Route | |
|---|---|
| `GET /app/api/admin/retention` | default, whether it is stored, built-ins, bounds, every account with its override |
| `PUT /app/api/admin/retention` | `{default:{keep_*, limit_bytes}, overrides?:{<account>:{keep_*?:n\|null, limit_bytes?:n\|null}}}`; an entry replaces that account's override as a whole (`{}` clears it), accounts not named are untouched; audit `retention.update` |
| `POST /app/api/admin/retention/preview` | same body, all optional; read-only (section 34.5) |
| `POST /app/api/admin/accounts/:id/cleanup` | prune (rules, then limit) and `gcBlobs` for one account now, with the stored policy; audit `retention.cleanup` |

Validation: integers 0 to 1000 per rule, limit 100 MiB to 10 TiB, account ids are ULIDs of existing accounts. The older
`PUT .../accounts/:id/quota` stays (any value 0 to 2^50) and edits the same column. The per-account limit in the PUT
overrides is `accounts.quota_bytes`; saving an entry without a limit sets it back to NULL.

### 34.4 Usage history

`usage_daily(account_id, day, used_bytes, snapshot_count)`, day = unix ms / 86400000. The cron upserts today's row after
pruning and `reconcileQuotas`, and drops rows older than 400 days. The first cron after the migration backfills the past
90 days once (`gc_state` row `usage_backfill_at`) from `blob_owners` x `blobs.created_at` and `snapshots.created_at`,
without overwriting rows. Blobs pruned since are not counted, so old days read low: it only has to make the graph
non-empty on day one.

### 34.5 Preview

`POST .../retention/preview` runs only SELECTs: one batch of three statements loads accounts, snapshots (with head flag
and manifest size) and reference rows (with blob sizes) for all accounts, one batch loads the growth history, then
`planAccount` runs per account in memory. Per account it returns `used_bytes`, `projected_bytes` (exact: the bytes that
stay referenced after the rules and the limit step), `head_bytes`, `freed_bytes`, `limit_bytes`, `snapshots_now`,
`snapshots_after`, `removed_by_rules`, `removed_by_limit`, `growth_bytes_per_day` and `full_by`. Growth is a least-squares
slope over the last 14 `usage_daily` points (days as x, so gaps are fine); with fewer than two points it is the bytes of
blobs created in the last 14 days divided by 14; clamped at 0. `full_by` is the UTC date `projected_bytes` reaches the
limit at that growth (today when already there), null for no growth or more than five years. Cost is linear in the
reference rows of all accounts (the walk is O(snapshots x blobs per set)); a few accounts with thousands of snapshots is
the design size.

### 34.6 GUI and CLI

Web app, Admin, **Backup retention** tab (`ui/src/views/Retention.tsx`): a form for the default, one card per account with
an "Override for this account" checkbox (empty field = inherit), and a debounced live preview per account: a stacked bar of
current data (heads) | history kept | would be freed (hatched), a marker for the limit, the same numbers as text, and
"At ~X/day this account is full by <date>" or "Not expected to fill up". Save asks for confirmation with the number of
snapshots and bytes the next nightly run will remove; "Run cleanup now" per account asks for confirmation too and uses the
saved settings. CLI: `foxsync status` prints, under the usage line, the effective rules and the limit
(`account.usage.retention` in `/api/overview`, read-only for devices; editing needs Access, so it is web only).

### 34.6a Reported bases

A computer keeps, per profile and layer, the last snapshot it synced (its base), and its next push is a delta against it.
While a browser stays open that base does not move for days, so the rules above could delete it and the push would fail with
`404 snapshot_not_found`. Each computer therefore reports its bases: `PUT /api/bases` with `{"bases":[{"profile_id","layer","snapshot_id"}]}`
replaces the device's whole set (table `device_bases`, migration 0019, keyed device + profile + layer + snapshot, because two
local variants of one profile can hold different bases). At most 500 entries; a malformed entry (bad id, unknown layer,
duplicate) is `400`, an entry naming another account's profile or a snapshot that is not in that profile and layer is skipped
silently, and the answer carries the stored count. A snapshot reported by a non-revoked device is treated like a layer head: kept
by `selectKeep`, never a candidate of the storage-limit step, and skipped by `foldAndDelete` (so its manifest and blobs stay
referenced and the GC keeps them). A revoked device's rows are ignored. The daemon reports once per round after the profiles
were handled, only when the set changed or every hour; a server without the route (404/405) is asked again only once a day,
without a log line.

### 34.6b Rules set by a newer foxsync

From 0.13 on there are backup rules this Worker does not know (backup groups, changes that wait a day). A newer Worker
marks its database with the row `prune_rules` in `server_settings`. While that row holds a number higher than 1, or
anything that is not a number, this Worker (`prunerules.ts`) cleans up nothing: the nightly run logs `prune_skipped` once,
and "Run cleanup now" answers 409 with "A newer foxsync set the backup rules; nothing is cleaned up until this server is
updated". Uploads go on. An account that is at its storage limit stays refused (429 `quota_exceeded`), since nothing is
freed for it: raise its limit under Admin, Accounts, or update the server.

### 34.7 Tests

`test/node/retention.test.ts`: ISO weeks, each rule, coverage by earlier rules, discarded-stays-discarded, UTC buckets,
heads and newest kept, plus `planAccount` (shared chunks counted once, heads and newest untouched, a 6000-long chain) and
the growth helpers. `test/workers/retention.test.ts`: migration 0012, admin-only access, validation, cron pruning by rule
overrides, limit-driven pruning with exact byte accounting and the real GC, the limit with heads over it, cleanup equals
preview, preview changes no table, growth and `full_by`, 1200 snapshots in one preview, usage upsert and backfill.
`ui/tests/manage.mjs` (run by `e2e-guimanage.sh`) edits a rule on the page, sees the preview request and bar, saves
through the confirmation and restores the defaults.

