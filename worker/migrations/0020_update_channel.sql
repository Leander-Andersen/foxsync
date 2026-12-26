-- foxsync D1 schema v20: account default update channel (DESIGN section 49.7). Additive only.
-- update_channel: 'main' | 'beta', NULL = not set = the default (main). Delivered to the daemons with the other sync settings.
ALTER TABLE accounts ADD COLUMN update_channel TEXT CHECK (update_channel IN ('main', 'beta'));
