-- foxsync D1 schema v26: deleting an account completely, in steps (0.13).
-- Additive only; a Worker from before this migration ignores all of it and keeps working.

ALTER TABLE accounts ADD COLUMN deleting_at INTEGER;
CREATE TABLE account_deletions (
  id            TEXT PRIMARY KEY,            -- ULID, also the pseudonym left in the audit log
  account_id    TEXT NOT NULL UNIQUE,
  step          TEXT NOT NULL,               -- see the list of steps
  state         TEXT NOT NULL CHECK (state IN ('running','failed','done')),
  emails        TEXT,                        -- JSON, needed until the last step; NULL when done
  ids           TEXT,                        -- JSON: device and profile ids for the audit step; NULL when done
  counts        TEXT,                        -- JSON: numbers only
  requested_by  TEXT NOT NULL,
  requested_at  INTEGER NOT NULL,
  not_before    INTEGER NOT NULL DEFAULT 0,
  lease_until   INTEGER,
  tries         INTEGER NOT NULL DEFAULT 0,  -- failures in a row
  next_at       INTEGER,                     -- after a failure: not tried by the cron before this
  tried_at      INTEGER,
  error_code    TEXT,
  finished_at   INTEGER
);
CREATE INDEX account_deletions_open ON account_deletions (state, not_before);
