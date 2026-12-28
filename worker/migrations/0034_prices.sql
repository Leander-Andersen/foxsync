-- What each account uses, for the Costs page (design section 121). One row per account and day (UTC); account_id '' is
-- work that belongs to nobody. tenant is '' while one server is one tenant.
CREATE TABLE usage_counters (
  tenant          TEXT    NOT NULL DEFAULT '',
  account_id      TEXT    NOT NULL,
  day             INTEGER NOT NULL,
  requests        INTEGER NOT NULL DEFAULT 0,
  d1_read         INTEGER NOT NULL DEFAULT 0,
  d1_written      INTEGER NOT NULL DEFAULT 0,
  r2_a            INTEGER NOT NULL DEFAULT 0,
  r2_b            INTEGER NOT NULL DEFAULT 0,
  do_requests     INTEGER NOT NULL DEFAULT 0,
  do_ms           INTEGER NOT NULL DEFAULT 0,
  do_read         INTEGER NOT NULL DEFAULT 0,
  do_written      INTEGER NOT NULL DEFAULT 0,
  mails           INTEGER NOT NULL DEFAULT 0,
  log_events      INTEGER NOT NULL DEFAULT 0,
  meter_rows      INTEGER NOT NULL DEFAULT 0,
  d1_bytes        INTEGER NOT NULL DEFAULT 0,
  diag_bytes      INTEGER NOT NULL DEFAULT 0,
  r2_shared_bytes INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (tenant, account_id, day)
) WITHOUT ROWID;
CREATE INDEX usage_counters_day ON usage_counters (day);
-- The size of a profile's Durable Object as it was at the last commit of the layer.
ALTER TABLE layer_heads ADD COLUMN do_bytes INTEGER;
-- From when on counting goes: the pages say it, and a month's forecast starts there.
INSERT OR IGNORE INTO server_settings (key, value, updated_at) VALUES ('usage_since', CAST(strftime('%s', 'now') AS INTEGER) * 1000, CAST(strftime('%s', 'now') AS INTEGER) * 1000);
