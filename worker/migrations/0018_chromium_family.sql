-- foxsync D1 schema v18: the Chromium browser family (DESIGN section 53). Needed because three tables restrict their values
-- with a CHECK constraint that SQLite cannot change in place:
--   snapshots.layer, layer_heads.layer  ('common','firefox','waterfox'): the Chromium browsers get native layers of their own
--   device_variants.family              ('firefox','waterfox'): a computer reports its Chromium variants too
-- The tables are rebuilt without the CHECK (the Worker validates layers and families against LAYERS / FAMILIES before it
-- writes). Rows, columns and indexes stay exactly as they were. profiles.family says which browser family a synced profile
-- belongs to: NULL = the Firefox family (every profile that exists today), 'chromium' = the Chromium family.
-- Backward compatible: a 0.10.x agent never sends or reads either value.

CREATE TABLE snapshots_new (
  id              TEXT PRIMARY KEY,
  profile_id      TEXT NOT NULL,
  layer           TEXT NOT NULL,
  parent_id       TEXT,
  merge_parent_id TEXT,
  device_id       TEXT NOT NULL,
  created_at      INTEGER NOT NULL,
  size            INTEGER NOT NULL,
  manifest_blob   TEXT NOT NULL,
  ref_parent      TEXT,
  ref_base        INTEGER NOT NULL DEFAULT 1
);
INSERT INTO snapshots_new (id, profile_id, layer, parent_id, merge_parent_id, device_id, created_at, size, manifest_blob, ref_parent, ref_base)
  SELECT id, profile_id, layer, parent_id, merge_parent_id, device_id, created_at, size, manifest_blob, ref_parent, ref_base FROM snapshots;
DROP TABLE snapshots;
ALTER TABLE snapshots_new RENAME TO snapshots;
CREATE INDEX snapshots_layer ON snapshots (profile_id, layer, created_at DESC, id DESC);
CREATE INDEX snapshots_manifest ON snapshots (manifest_blob);
CREATE INDEX snapshots_ref_parent ON snapshots (ref_parent) WHERE ref_parent IS NOT NULL;
CREATE INDEX snapshots_created ON snapshots (created_at, id);
CREATE INDEX snapshots_legacy ON snapshots (created_at) WHERE ref_base = 1;

CREATE TABLE layer_heads_new (
  profile_id  TEXT NOT NULL,
  layer       TEXT NOT NULL,
  snapshot_id TEXT NOT NULL,
  updated_at  INTEGER NOT NULL,
  PRIMARY KEY (profile_id, layer)
) WITHOUT ROWID;
INSERT INTO layer_heads_new (profile_id, layer, snapshot_id, updated_at) SELECT profile_id, layer, snapshot_id, updated_at FROM layer_heads;
DROP TABLE layer_heads;
ALTER TABLE layer_heads_new RENAME TO layer_heads;
CREATE INDEX layer_heads_snapshot ON layer_heads (snapshot_id);

CREATE TABLE device_variants_new (
  device_id      TEXT NOT NULL,
  profile_id     TEXT NOT NULL,
  family         TEXT NOT NULL,
  local_name     TEXT NOT NULL,
  last_push_at   INTEGER,
  last_apply_at  INTEGER,
  pending_remote INTEGER NOT NULL DEFAULT 0,
  in_use         INTEGER NOT NULL DEFAULT 0,
  guard          TEXT,
  conflicts      INTEGER NOT NULL DEFAULT 0,
  reported_at    INTEGER NOT NULL,
  PRIMARY KEY (device_id, profile_id, family, local_name)
) WITHOUT ROWID;
INSERT INTO device_variants_new SELECT device_id, profile_id, family, local_name, last_push_at, last_apply_at, pending_remote, in_use, guard, conflicts, reported_at FROM device_variants;
DROP TABLE device_variants;
ALTER TABLE device_variants_new RENAME TO device_variants;
CREATE INDEX device_variants_profile ON device_variants (profile_id);

ALTER TABLE profiles ADD COLUMN family TEXT;
