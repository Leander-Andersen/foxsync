-- foxsync D1 schema v9: key endorsements (DESIGN section 31, 0.8.0). Additive only.
-- endorsement = hex(HMAC-SHA256(HKDF(old master key, "foxsync v1 key-endorse"), "foxsync key-endorse v1" || new key id || commit(new key))).
-- A device that holds both keys makes it, so another device that trusts the old key can trust the new one. The server
-- cannot make or check one; it only stores them and hands them back in GET /api/me (account.endorsements).
CREATE TABLE key_endorsements (
  key_id            TEXT NOT NULL,        -- the endorsed key
  endorsed_by       TEXT NOT NULL,        -- the endorsing key
  account_id        TEXT NOT NULL,
  endorsement       TEXT NOT NULL,        -- 64 lowercase hex characters
  created_by_device TEXT,
  created_at        INTEGER NOT NULL,
  PRIMARY KEY (key_id, endorsed_by)
) WITHOUT ROWID;
CREATE INDEX key_endorsements_account ON key_endorsements (account_id);
