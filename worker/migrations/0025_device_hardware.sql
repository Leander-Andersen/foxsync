-- foxsync D1 schema v25: hardware ids of computers, to recognise one an administrator blocked (0.13).
-- Additive only; a Worker from before this migration ignores all of it and keeps working.

CREATE TABLE device_hardware (
  device_id TEXT NOT NULL, kind TEXT NOT NULL CHECK (kind IN ('nic','disk','board')), hash TEXT NOT NULL, seen_at INTEGER NOT NULL,
  PRIMARY KEY (device_id, hash)
) WITHOUT ROWID;
CREATE INDEX device_hardware_hash ON device_hardware (hash);
CREATE TABLE hardware_blocks (
  id TEXT PRIMARY KEY, device_id TEXT NOT NULL, account_id TEXT, key_id TEXT NOT NULL,
  reason TEXT, blocked_by TEXT NOT NULL, blocked_at INTEGER NOT NULL
);
CREATE UNIQUE INDEX hardware_blocks_device ON hardware_blocks (device_id);
CREATE TABLE hardware_block_parts (block_id TEXT NOT NULL, kind TEXT NOT NULL, hash TEXT NOT NULL, PRIMARY KEY (block_id, hash)) WITHOUT ROWID;
CREATE INDEX hardware_block_parts_hash ON hardware_block_parts (hash);
ALTER TABLE devices ADD COLUMN hardware_state TEXT;       -- NULL = never sent, 'known', 'virtual', 'none'
ALTER TABLE enrollments ADD COLUMN hardware TEXT;         -- JSON of stored hashes; goes with the enrollment row
CREATE INDEX devices_seen ON devices (last_seen_at);
