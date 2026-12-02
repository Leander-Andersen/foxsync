-- TEMPORARY developer diagnostics (docs/DESIGN.md section 18). Remove with a later migration that drops
-- this table (docs/DEPLOY.md, "Removing the diagnostics channel"); never edit this file once shipped.
-- Timestamps are unix epoch milliseconds. Rows older than 14 days are deleted by the daily cron.

CREATE TABLE diag_events (
  id            INTEGER PRIMARY KEY AUTOINCREMENT,
  received_at   INTEGER NOT NULL,
  batch_id      TEXT NOT NULL,            -- one POST; the rate limit counts distinct batches
  device_id     TEXT NOT NULL,
  account_id    TEXT NOT NULL,
  agent_version TEXT NOT NULL,
  os            TEXT NOT NULL,
  arch          TEXT NOT NULL,
  client_ts     INTEGER,                  -- the agent's clock, informational
  kind          TEXT NOT NULL CHECK (kind IN ('error','warn','timing','resource','info')),
  event         TEXT NOT NULL,
  file          TEXT,                     -- profile-relative file name, never an absolute path
  duration_ms   INTEGER,
  data          TEXT                      -- small JSON object: counts, sizes, scrubbed messages
);
CREATE INDEX diag_events_received ON diag_events (received_at);
CREATE INDEX diag_events_device ON diag_events (device_id, received_at);
