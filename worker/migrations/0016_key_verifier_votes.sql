-- foxsync D1 schema v16: pending key verifiers (DESIGN section 51, WS-13).
-- For keys made before 0.5.1 (verifier_hash NULL) a device that holds the key proposes the verifier hash here. The hash only
-- becomes account_keys.verifier_hash when two different, not revoked devices of the account propose the same value, or when the
-- account's owner (browser session) accepts one proposal. One row per (key, device): a device cannot vote twice.
CREATE TABLE key_verifier_votes (
  key_id     TEXT NOT NULL,
  device_id  TEXT NOT NULL,
  hash       TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  PRIMARY KEY (key_id, device_id)
);
