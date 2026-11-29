-- Local variants as reported by each device (metadata only, replaced wholesale on every report).
CREATE TABLE device_variants (
  device_id      TEXT NOT NULL,
  profile_id     TEXT NOT NULL,
  family         TEXT NOT NULL CHECK (family IN ('firefox','waterfox')),
  local_name     TEXT NOT NULL,
  last_push_at   INTEGER,
  last_apply_at  INTEGER,
  pending_remote INTEGER NOT NULL DEFAULT 0,
  in_use         INTEGER NOT NULL DEFAULT 0,
  guard          TEXT,                    -- JSON {flagged, opened_by, restored} or NULL
  conflicts      INTEGER NOT NULL DEFAULT 0,
  reported_at    INTEGER NOT NULL,
  PRIMARY KEY (device_id, profile_id, family, local_name)
) WITHOUT ROWID;
CREATE INDEX device_variants_profile ON device_variants (profile_id);
