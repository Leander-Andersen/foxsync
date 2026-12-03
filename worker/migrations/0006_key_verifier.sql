-- foxsync D1 schema v6: per-key proof-of-possession verifier (DESIGN section 14, "0.5.1").
-- verifier_hash = hex(SHA-256(v)) where v = HKDF-SHA256(master key, info "foxsync v1 key-verifier" || 0x00 || key id).
-- The server never learns the key or v, only this hash. NULL = not recorded yet (every key made before 0.5.1):
-- a device that already holds the key sets it once, from its own copy (set-once, never overwritten).
ALTER TABLE account_keys ADD COLUMN verifier_hash TEXT;
