-- foxsync D1 schema v12: backup retention (DESIGN section 34). Additive only; a Worker from before this migration
-- ignores the new tables and keeps working.
--
-- Environment-wide default: one row (id = 1), written by the administrator. No row means the built-in defaults
-- (keep-last 10, hourly 24, daily 14, weekly 8, monthly 12, yearly 2; limit 20 GiB). A rule is a non-negative
-- integer, 0 = off. storage_limit_bytes NULL = the built-in 20 GiB.
CREATE TABLE retention_settings (
  id                  INTEGER PRIMARY KEY CHECK (id = 1),
  keep_last           INTEGER NOT NULL,
  keep_hourly         INTEGER NOT NULL,
  keep_daily          INTEGER NOT NULL,
  keep_weekly         INTEGER NOT NULL,
  keep_monthly        INTEGER NOT NULL,
  keep_yearly         INTEGER NOT NULL,
  storage_limit_bytes INTEGER,
  updated_at          INTEGER NOT NULL,
  updated_by          TEXT
);

-- Per-account override of the rules. Every column is nullable: NULL = inherit the environment default for that rule,
-- 0 = switched off for this account. (The per-account storage limit stays accounts.quota_bytes, section 32.)
CREATE TABLE account_retention (
  account_id   TEXT PRIMARY KEY,
  keep_last    INTEGER,
  keep_hourly  INTEGER,
  keep_daily   INTEGER,
  keep_weekly  INTEGER,
  keep_monthly INTEGER,
  keep_yearly  INTEGER,
  updated_at   INTEGER NOT NULL,
  updated_by   TEXT
) WITHOUT ROWID;

-- One row per account per UTC day (day = unix ms / 86400000), written by the daily cron after pruning. The first cron
-- run after this migration also backfills past days from blob and snapshot created_at (approximate).
CREATE TABLE usage_daily (
  account_id     TEXT    NOT NULL,
  day            INTEGER NOT NULL,
  used_bytes     INTEGER NOT NULL,
  snapshot_count INTEGER NOT NULL,
  PRIMARY KEY (account_id, day)
) WITHOUT ROWID;
