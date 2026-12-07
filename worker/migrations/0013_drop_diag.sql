-- foxsync D1 schema v13: the temporary diagnostics channel is gone, so is its table. 0004_diag.sql stays as shipped.
DROP TABLE IF EXISTS diag_events;
