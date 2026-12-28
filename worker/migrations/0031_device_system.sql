-- foxsync D1 schema v31: the system a computer's foxsync runs on ("windows" or "linux", from its user agent). A release
-- may hold no Windows programs, so which version a computer can get, and its minimum, depend on it. Additive only.

ALTER TABLE devices ADD COLUMN agent_os TEXT;
