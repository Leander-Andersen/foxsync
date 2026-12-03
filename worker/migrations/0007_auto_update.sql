-- foxsync D1 schema v7: account-level "install updates automatically" (DESIGN section 22). Additive only.
-- auto_update: 1 = on, 0 = off, NULL = not set = the default (on). Delivered to the daemons with the other sync settings.
ALTER TABLE accounts ADD COLUMN auto_update INTEGER;
