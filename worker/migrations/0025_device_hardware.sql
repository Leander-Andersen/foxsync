-- foxsync D1 schema v25: hardware ids of computers, to recognise one an administrator blocked (0.13, DESIGN section 99).
-- Additive only; a Worker from before this migration ignores all of it and keeps working.
-- A "part" is one physical piece (a card, a disk, the mainboard). Systems read several values for one piece (a disk's
-- serial and identifier, the system UUID and the board serial): they share the part number and count once.

CREATE TABLE device_hardware (
  device_id TEXT NOT NULL, part INTEGER NOT NULL, kind TEXT NOT NULL CHECK (kind IN ('nic','disk','disk-id','board','system-uuid')),
  hash TEXT NOT NULL, key_id TEXT NOT NULL, seen_at INTEGER NOT NULL,
  PRIMARY KEY (device_id, part, kind, hash)
) WITHOUT ROWID;
CREATE INDEX device_hardware_hash ON device_hardware (hash);
CREATE TABLE hardware_blocks (
  id TEXT PRIMARY KEY, device_id TEXT NOT NULL, account_id TEXT, key_id TEXT NOT NULL,
  reason TEXT, blocked_by TEXT NOT NULL, blocked_at INTEGER NOT NULL
);
CREATE UNIQUE INDEX hardware_blocks_device ON hardware_blocks (device_id);
CREATE TABLE hardware_block_parts (
  block_id TEXT NOT NULL, part INTEGER NOT NULL, kind TEXT NOT NULL, hash TEXT NOT NULL,
  common INTEGER NOT NULL DEFAULT 0,  -- 1: stood on many computers when the block was made; it tells nothing
  PRIMARY KEY (block_id, part, kind, hash)
) WITHOUT ROWID;
CREATE INDEX hardware_block_parts_hash ON hardware_block_parts (hash);
-- One computer an administrator lets in although a block matches it. parts: JSON of stored hashes.
CREATE TABLE hardware_exceptions (
  id TEXT PRIMARY KEY, block_id TEXT NOT NULL, parts TEXT NOT NULL, made_by TEXT NOT NULL, made_at INTEGER NOT NULL
);
CREATE INDEX hardware_exceptions_block ON hardware_exceptions (block_id);
-- Every refusal: which block caused it and what matched, so that a wrong one can be found and put right. 90 days.
CREATE TABLE hardware_refusals (
  id TEXT PRIMARY KEY, at INTEGER NOT NULL, user_code TEXT NOT NULL, account_id TEXT, name TEXT NOT NULL,
  block_device_id TEXT NOT NULL, kinds TEXT NOT NULL, shared INTEGER NOT NULL, of_parts INTEGER NOT NULL,
  parts TEXT NOT NULL, key_id TEXT NOT NULL, allowed_at INTEGER, allowed_by TEXT
);
CREATE INDEX hardware_refusals_at ON hardware_refusals (at);
ALTER TABLE devices ADD COLUMN hardware_state TEXT;       -- NULL = never sent, 'known', 'virtual', 'none'
ALTER TABLE devices ADD COLUMN block_match TEXT;          -- the blocked computer whose hardware this one looks like
ALTER TABLE enrollments ADD COLUMN hardware TEXT;         -- JSON of stored hashes; goes with the enrollment row
ALTER TABLE enrollments ADD COLUMN deny_reason TEXT;      -- 'blocked' when an administrator's block refused it
CREATE INDEX devices_seen ON devices (last_seen_at);
