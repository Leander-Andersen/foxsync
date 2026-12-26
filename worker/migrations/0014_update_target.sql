-- foxsync D1 schema v14: update control (DESIGN section 49). Additive only; a Worker from before this migration
-- ignores the new columns and table and keeps working.
--
-- agent_version: the version a device reported in its user-agent ("foxsync-agent/<version> (<os>; <arch>)") on its
-- last request, agent_version_at when it was last written. NULL = never reported (an agent older than 0.11).
ALTER TABLE devices ADD COLUMN agent_version TEXT;
ALTER TABLE devices ADD COLUMN agent_version_at INTEGER;

-- The version the computers run, set by an administrator: one row (id = 1). No row = the newest plain release in R2.
-- rollback = 1: the target was chosen as an explicit roll back, so agents may install it although it is older than
-- what they run (only at or above the floor the signed manifests carry).
CREATE TABLE update_target (
  id         INTEGER PRIMARY KEY CHECK (id = 1),
  version    TEXT    NOT NULL,
  rollback   INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL,
  updated_by TEXT
);
