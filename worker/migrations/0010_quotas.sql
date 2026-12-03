-- foxsync D1 schema v10: 0.8.0 per-account quotas and the enrollment approval preview (DESIGN section 32). Additive only.
-- Storage: quota_bytes is an administrator override (NULL = the default, 20 GiB); used_bytes is a running counter of the
-- account's stored blob bytes (blob_owners x blobs.size), kept on blob upload and corrected by the nightly cron.
ALTER TABLE accounts ADD COLUMN quota_bytes INTEGER;
ALTER TABLE accounts ADD COLUMN used_bytes INTEGER NOT NULL DEFAULT 0;
UPDATE accounts SET used_bytes = COALESCE(
  (SELECT SUM(b.size) FROM blob_owners o JOIN blobs b ON b.id = o.blob_id WHERE o.account_id = accounts.id), 0);

-- Commits accepted per account per UTC day (day = unix ms / 86400000); old days are dropped by the cron.
CREATE TABLE commit_counts (
  account_id TEXT    NOT NULL,
  day        INTEGER NOT NULL,
  n          INTEGER NOT NULL,
  PRIMARY KEY (account_id, day)
) WITHOUT ROWID;

-- Two-letter country the enrollment request came from (request.cf.country), shown to the approver.
ALTER TABLE enrollments ADD COLUMN country TEXT;
