-- foxsync D1 schema v30: what each computer says about its own state (listed codes and times). Additive only: a Worker
-- from before this migration ignores the columns.

ALTER TABLE devices ADD COLUMN health TEXT;
ALTER TABLE devices ADD COLUMN health_at INTEGER;
-- the agent version that sent it: after another version took over, the old report says nothing
ALTER TABLE devices ADD COLUMN health_version TEXT;
