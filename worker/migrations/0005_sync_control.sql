-- foxsync D1 schema v5: web-managed sync control (DESIGN section 20). Additive only; timestamps are unix epoch ms.
-- sync_requested_at: "Ask my computers to sync" (set by the web app, read by each daemon on its poll).
-- push_every_min / poll_every_min / sync_paused: account-wide sync settings (NULL = the agent's built-in default).
ALTER TABLE accounts ADD COLUMN sync_requested_at INTEGER;
ALTER TABLE accounts ADD COLUMN push_every_min INTEGER;
ALTER TABLE accounts ADD COLUMN poll_every_min INTEGER;
ALTER TABLE accounts ADD COLUMN sync_paused INTEGER NOT NULL DEFAULT 0;
-- last time this device finished a sync cycle (reported by the device with its own clock)
ALTER TABLE devices ADD COLUMN last_sync_at INTEGER;
