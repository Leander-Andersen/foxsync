-- foxsync D1 schema v19: bases a computer reports (DESIGN section 34, "Reported bases"). A computer keeps, per profile
-- mapping and layer, the last snapshot it synced (its base) and the next push is a delta against it. While a browser
-- stays open that base can be days old, so retention must not delete it. PUT /api/bases replaces the device's rows;
-- pruning treats a snapshot named here by a non-revoked device like a layer head.
-- The snapshot is part of the key: two local variants of one profile (say Firefox and Waterfox) can hold different bases
-- of the same layer.
-- Additive: an older Worker version ignores the table, an older agent never reports.
CREATE TABLE device_bases (
  device_id   TEXT NOT NULL,
  profile_id  TEXT NOT NULL,
  layer       TEXT NOT NULL,
  snapshot_id TEXT NOT NULL,
  reported_at INTEGER NOT NULL,
  PRIMARY KEY (device_id, profile_id, layer, snapshot_id)
) WITHOUT ROWID;
CREATE INDEX device_bases_snapshot ON device_bases (snapshot_id);
