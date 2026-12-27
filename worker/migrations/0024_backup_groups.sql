-- foxsync D1 schema v24: backup groups, rules that several accounts or profiles share (0.13).
-- Additive only; a Worker from before this migration ignores all of it and keeps working. It also prunes without groups.

CREATE TABLE backup_groups (
  id TEXT PRIMARY KEY, name TEXT NOT NULL,
  keep_last INTEGER NOT NULL, keep_hourly INTEGER NOT NULL, keep_daily INTEGER NOT NULL,
  keep_weekly INTEGER NOT NULL, keep_monthly INTEGER NOT NULL, keep_yearly INTEGER NOT NULL,
  storage_limit_bytes INTEGER,
  created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL, updated_by TEXT
);
CREATE UNIQUE INDEX backup_groups_name ON backup_groups (name COLLATE NOCASE);
CREATE TABLE backup_group_profiles (profile_id TEXT PRIMARY KEY, group_id TEXT NOT NULL) WITHOUT ROWID;
CREATE INDEX backup_group_profiles_group ON backup_group_profiles (group_id);
ALTER TABLE accounts ADD COLUMN backup_group_id TEXT;
ALTER TABLE accounts ADD COLUMN prune_hold_until INTEGER;
CREATE INDEX accounts_backup_group ON accounts (backup_group_id);
-- changes that delete more, for the day in which they wait and can be taken back (entries: what each stored value was
-- before; old: the rules from before, resolved per account and profile, which go on until `until`)
CREATE TABLE backup_changes (
  id TEXT PRIMARY KEY, at INTEGER NOT NULL, actor TEXT NOT NULL, action TEXT NOT NULL, name TEXT NOT NULL,
  accounts INTEGER NOT NULL, entries TEXT NOT NULL, old TEXT NOT NULL, until INTEGER NOT NULL, cancelled_at INTEGER
);
