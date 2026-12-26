-- foxsync D1 schema v27: mail settings, invitations, and addresses still to take off the login list (0.13).
-- Additive only; a Worker from before this migration ignores all of it and keeps working.

CREATE TABLE mail_settings (
  id INTEGER PRIMARY KEY CHECK (id = 1), host TEXT NOT NULL, port INTEGER NOT NULL CHECK (port IN (465, 587)),
  username TEXT NOT NULL, password_box TEXT NOT NULL, from_name TEXT NOT NULL, from_address TEXT NOT NULL,
  per_minute INTEGER NOT NULL DEFAULT 20, per_day INTEGER NOT NULL DEFAULT 500,
  last_test_at INTEGER, last_test_error TEXT, updated_at INTEGER NOT NULL, updated_by TEXT,
  per_hour INTEGER NOT NULL DEFAULT 200, lease_until INTEGER, queue_error TEXT
);
CREATE TABLE invites (
  email TEXT PRIMARY KEY, alias TEXT, name TEXT,
  created_at INTEGER NOT NULL, created_by TEXT NOT NULL, expires_at INTEGER NOT NULL,
  withdrawn_at INTEGER, used_at INTEGER, account_id TEXT,
  mail_state TEXT NOT NULL CHECK (mail_state IN ('none','queued','sending','sent','failed')),
  mail_tries INTEGER NOT NULL DEFAULT 0, mail_next_at INTEGER, claimed_at INTEGER, sent_at INTEGER, mail_error TEXT,
  list_state TEXT NOT NULL CHECK (list_state IN ('off','pending','done','remove','failed')),
  list_added_by_us INTEGER NOT NULL DEFAULT 0, alias_added_by_us INTEGER NOT NULL DEFAULT 0
) WITHOUT ROWID;
CREATE UNIQUE INDEX invites_alias ON invites (alias) WHERE alias IS NOT NULL;
CREATE INDEX invites_mail ON invites (mail_state, mail_next_at);
CREATE INDEX invites_list ON invites (list_state);
CREATE INDEX invites_sent ON invites (sent_at);
CREATE TABLE access_list_removals (email TEXT PRIMARY KEY, requested_at INTEGER NOT NULL, tries INTEGER NOT NULL DEFAULT 0) WITHOUT ROWID;
-- What the invitations keep between runs (one row): the site address that goes into the mail, the leases of the two
-- jobs, why mail or the login list is held, and the numbers of the last comparison with the list.
CREATE TABLE invite_state (
  id INTEGER PRIMARY KEY CHECK (id = 1), origin TEXT,
  mail_lease INTEGER, mail_stop TEXT, mail_stop_at INTEGER,
  list_lease INTEGER, list_error TEXT, list_next_at INTEGER, list_used INTEGER, list_missing INTEGER, list_checked_at INTEGER
);
INSERT OR IGNORE INTO invite_state (id) VALUES (1);
