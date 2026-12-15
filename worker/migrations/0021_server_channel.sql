-- foxsync D1 schema v21: server-wide settings (DESIGN section 49.7). Additive only.
-- One row per setting. 'update_channel' = 'main' | 'beta': the release channel every computer follows (no row = main).
-- accounts.update_channel (migration 0020) is now the administrator's per-account override for testing (NULL = follow the server).
CREATE TABLE IF NOT EXISTS server_settings (
  key        TEXT PRIMARY KEY,
  value      TEXT NOT NULL,
  updated_at INTEGER NOT NULL,
  updated_by TEXT
);
