-- foxsync D1 schema v1. All timestamps are unix epoch milliseconds.

CREATE TABLE devices (
  id          TEXT PRIMARY KEY,           -- ULID
  name        TEXT NOT NULL,
  pubkey      TEXT NOT NULL,              -- age X25519 recipient
  wrapped_key TEXT,                       -- master key wrapped to pubkey (opaque)
  created_at  INTEGER NOT NULL,
  last_seen_at INTEGER,
  revoked_at  INTEGER
);

CREATE TABLE enrollments (
  user_code        TEXT PRIMARY KEY,      -- XXXX-XXXX
  device_code_hash TEXT NOT NULL UNIQUE,  -- sha256 hex
  name             TEXT NOT NULL,
  pubkey           TEXT NOT NULL,
  ip_hash          TEXT NOT NULL,         -- sha256 hex of client IP (rate limiting only)
  status           TEXT NOT NULL CHECK (status IN ('pending','approved','denied','consumed')),
  device_id        TEXT,
  created_at       INTEGER NOT NULL,
  expires_at       INTEGER NOT NULL
);
CREATE INDEX enrollments_ip ON enrollments (ip_hash, status, expires_at);

CREATE TABLE refresh_tokens (
  token_hash TEXT PRIMARY KEY,            -- sha256 hex
  device_id  TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  used_at    INTEGER                      -- set on rotation; reuse => device revoked
);
CREATE INDEX refresh_tokens_device ON refresh_tokens (device_id);

CREATE TABLE access_tokens (
  token_hash TEXT PRIMARY KEY,            -- sha256 hex
  device_id  TEXT NOT NULL,
  expires_at INTEGER NOT NULL
);
CREATE INDEX access_tokens_device ON access_tokens (device_id);

CREATE TABLE profiles (
  id         TEXT PRIMARY KEY,            -- ULID
  name       TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  created_by TEXT,
  deleted_at INTEGER                      -- soft delete
);

CREATE TABLE snapshots (
  id              TEXT PRIMARY KEY,       -- ULID (server generated)
  profile_id      TEXT NOT NULL,
  layer           TEXT NOT NULL CHECK (layer IN ('common','firefox','waterfox')),
  parent_id       TEXT,
  merge_parent_id TEXT,
  device_id       TEXT NOT NULL,
  created_at      INTEGER NOT NULL,
  size            INTEGER NOT NULL,
  manifest_blob   TEXT NOT NULL
);
CREATE INDEX snapshots_layer ON snapshots (profile_id, layer, created_at DESC, id DESC);
CREATE INDEX snapshots_manifest ON snapshots (manifest_blob);

-- Blob ids each snapshot references (supplied by the client; manifests are encrypted).
CREATE TABLE snapshot_blobs (
  snapshot_id TEXT NOT NULL,
  blob_id     TEXT NOT NULL,
  PRIMARY KEY (snapshot_id, blob_id)
) WITHOUT ROWID;
CREATE INDEX snapshot_blobs_blob ON snapshot_blobs (blob_id);

-- Mirror of the authoritative heads held in each ProfileDO.
CREATE TABLE layer_heads (
  profile_id  TEXT NOT NULL,
  layer       TEXT NOT NULL CHECK (layer IN ('common','firefox','waterfox')),
  snapshot_id TEXT NOT NULL,
  updated_at  INTEGER NOT NULL,
  PRIMARY KEY (profile_id, layer)
) WITHOUT ROWID;

-- One row per uploaded blob. last_seen_at is bumped by /api/blobs/check so GC
-- does not delete a blob a client is about to reference.
CREATE TABLE blobs (
  id           TEXT PRIMARY KEY,          -- 64 hex
  size         INTEGER NOT NULL,
  created_at   INTEGER NOT NULL,
  last_seen_at INTEGER NOT NULL
) WITHOUT ROWID;
CREATE INDEX blobs_age ON blobs (created_at);
