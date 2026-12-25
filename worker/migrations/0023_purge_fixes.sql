-- foxsync D1 schema v23: what "start over" and "remove for good" need to refuse when in doubt (DESIGN section 93).
-- Additive only; a Worker from before this migration ignores all of it and keeps working.

-- Who is deleting a marked blob's object right now: nobody else sends a delete until finish_until has passed.
ALTER TABLE blobs ADD COLUMN finisher TEXT;
ALTER TABLE blobs ADD COLUMN finish_until INTEGER;

-- The key of a removed profile (NULL: none, or removed by an older Worker).
ALTER TABLE removed_profiles ADD COLUMN key_id TEXT;

-- Held by the request that moves a start over on from a waiting computer's poll.
ALTER TABLE key_resets ADD COLUMN moving_until INTEGER;

-- When a computer last said which keys it holds (GET /api/me?held=), and whether it holds more than it could list.
-- NULL: never, so its program may be one that cannot say. 0: said before the accounts were merged.
ALTER TABLE devices ADD COLUMN keys_reported_at INTEGER;
ALTER TABLE devices ADD COLUMN keys_reported_more INTEGER NOT NULL DEFAULT 0;

-- The check value a copy a computer registered itself was proven against: what an administrator's reset takes back.
ALTER TABLE device_keys ADD COLUMN proof_hash TEXT;

-- A computer that showed it uses a key. Kept when what showed it goes: an upload that retention folds away, a folder that
-- was unlinked, a proposal for the check value that was removed.
CREATE TABLE key_signs (
  key_id    TEXT NOT NULL,
  device_id TEXT NOT NULL,
  PRIMARY KEY (key_id, device_id)
) WITHOUT ROWID;

INSERT OR IGNORE INTO key_signs (key_id, device_id)
SELECT p.key_id, s.device_id FROM snapshots s JOIN profiles p ON p.id = s.profile_id WHERE p.key_id IS NOT NULL;

INSERT OR IGNORE INTO key_signs (key_id, device_id)
SELECT p.key_id, v.device_id FROM device_variants v JOIN profiles p ON p.id = v.profile_id WHERE p.key_id IS NOT NULL;

INSERT OR IGNORE INTO key_signs (key_id, device_id)
SELECT p.key_id, b.device_id FROM device_bases b JOIN profiles p ON p.id = b.profile_id WHERE p.key_id IS NOT NULL;
