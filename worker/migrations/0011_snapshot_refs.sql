-- foxsync D1 schema v11: snapshot references become deltas (DESIGN section 33). Additive and
-- backward compatible: a Worker from before this migration still reads and writes full reference
-- sets, which this schema treats as "base" snapshots.
--
-- snapshot_blobs(snapshot_id, blob_id, dead): the reference events of a snapshot.
--   dead = 0  "birth": the blob is in the snapshot and was not in the snapshot's ref parent
--   dead = 1  "death": the blob was in the ref parent and is not in the snapshot
-- Every row that exists before this migration is a birth (dead defaults to 0).
ALTER TABLE snapshot_blobs ADD COLUMN dead INTEGER NOT NULL DEFAULT 0;

-- snapshots.ref_base = 1: the births of this snapshot are its complete blob set (every row written
-- before this migration; chain walks stop here). ref_base = 0: the blob set is the ref parent's set
-- plus births minus deaths. ref_parent is the snapshot the delta is relative to; unlike parent_id it
-- is re-pointed when a snapshot is pruned, so it never names a missing snapshot.
ALTER TABLE snapshots ADD COLUMN ref_parent TEXT;
ALTER TABLE snapshots ADD COLUMN ref_base INTEGER NOT NULL DEFAULT 1;
CREATE INDEX snapshots_ref_parent ON snapshots (ref_parent) WHERE ref_parent IS NOT NULL;
-- retention scan (oldest first) and its day-range probe
CREATE INDEX snapshots_created ON snapshots (created_at, id);
-- legacy full-set snapshots still waiting to be converted to deltas by the cron
CREATE INDEX snapshots_legacy ON snapshots (created_at) WHERE ref_base = 1;
-- "is this snapshot a head?" (retention scan, prune)
CREATE INDEX layer_heads_snapshot ON layer_heads (snapshot_id);

-- "is this blob referenced?" only asks about births.
DROP INDEX snapshot_blobs_blob;
CREATE INDEX snapshot_blobs_live ON snapshot_blobs (blob_id) WHERE dead = 0;

-- Reference rows per profile (account quota: the sum over the account's profiles). Created lazily by
-- the first commit after the migration and by the cron; recounted by the cron after it changes rows.
CREATE TABLE profile_refs (
  profile_id TEXT PRIMARY KEY,
  n_rows     INTEGER NOT NULL
) WITHOUT ROWID;

-- Small key/value state for the cron (when the rare jobs last ran).
CREATE TABLE gc_state (
  name  TEXT PRIMARY KEY,
  value INTEGER NOT NULL
) WITHOUT ROWID;
