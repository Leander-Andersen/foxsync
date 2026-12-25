-- foxsync D1 schema v22: deleted profiles are removed for good, and "start over with a new key" (DESIGN section 93).
-- Additive only; a Worker from before this migration ignores the new tables and keeps working.

-- What is left of a removed synced profile: enough for a computer that still has it linked to be told it was deleted.
-- done = 0: its snapshot rows are still being removed (the next request or cron run goes on).
CREATE TABLE removed_profiles (
  id         TEXT PRIMARY KEY,
  account_id TEXT NOT NULL,
  deleted_at INTEGER NOT NULL,
  removed_at INTEGER NOT NULL,
  done       INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX removed_profiles_account ON removed_profiles (account_id);
CREATE INDEX removed_profiles_pending ON removed_profiles (done) WHERE done = 0;

-- A start over under way. While the row exists no first key is accepted for the account.
-- full = 1: every key of the account was lost, so the account must own no blob at all when it ends.
CREATE TABLE key_resets (
  account_id TEXT PRIMARY KEY,
  started_at INTEGER NOT NULL,
  actor      TEXT NOT NULL,
  full       INTEGER NOT NULL
) WITHOUT ROWID;

-- The blobs a start over still has to take from the account, written in the batch that starts it.
CREATE TABLE key_reset_blobs (
  account_id TEXT NOT NULL,
  blob_id    TEXT NOT NULL,
  PRIMARY KEY (account_id, blob_id)
) WITHOUT ROWID;

-- Profiles deleted before this version get their 30 days from now, not from the day they were deleted.
INSERT INTO server_settings (key, value, updated_at)
VALUES ('purge_floor', CAST(CAST(strftime('%s', 'now') AS INTEGER) * 1000 AS TEXT), CAST(strftime('%s', 'now') AS INTEGER) * 1000)
ON CONFLICT (key) DO NOTHING;
