-- foxsync D1 schema v27: mail settings, invitations, and addresses still to take off the login list (0.13).
-- Additive only; a Worker from before this migration ignores all of it and keeps working.

CREATE TABLE mail_settings (
  id INTEGER PRIMARY KEY CHECK (id = 1), host TEXT NOT NULL, port INTEGER NOT NULL CHECK (port IN (465, 587)),
  username TEXT NOT NULL, password_box TEXT NOT NULL, from_name TEXT NOT NULL, from_address TEXT NOT NULL,
  per_minute INTEGER NOT NULL DEFAULT 20, per_day INTEGER NOT NULL DEFAULT 500,
  last_test_at INTEGER, last_test_error TEXT, updated_at INTEGER NOT NULL, updated_by TEXT,
  per_hour INTEGER NOT NULL DEFAULT 200, lease_until INTEGER, queue_error TEXT,
  -- a server that could not be reached: nothing is tried before hold_until, and no mail loses a try
  hold_until INTEGER, holds INTEGER NOT NULL DEFAULT 0, hold_error TEXT
);
CREATE TABLE invites (
  email TEXT PRIMARY KEY, alias TEXT, name TEXT,
  created_at INTEGER NOT NULL, created_by TEXT NOT NULL, expires_at INTEGER NOT NULL,
  withdrawn_at INTEGER, used_at INTEGER, account_id TEXT,
  mail_state TEXT NOT NULL CHECK (mail_state IN ('none','queued','sending','sent','failed')),
  mail_tries INTEGER NOT NULL DEFAULT 0, mail_next_at INTEGER, claimed_at INTEGER, sent_at INTEGER, mail_error TEXT,
  list_state TEXT NOT NULL CHECK (list_state IN ('off','pending','done','remove','failed')),
  list_added_by_us INTEGER NOT NULL DEFAULT 0, alias_added_by_us INTEGER NOT NULL DEFAULT 0,
  -- the address Cloudflare refused to take on the login list
  list_refused TEXT
) WITHOUT ROWID;
CREATE UNIQUE INDEX invites_alias ON invites (alias) WHERE alias IS NOT NULL;
CREATE INDEX invites_mail ON invites (mail_state, mail_next_at);
CREATE INDEX invites_list ON invites (list_state);
CREATE INDEX invites_sent ON invites (sent_at);
CREATE TABLE access_list_removals (email TEXT PRIMARY KEY, requested_at INTEGER NOT NULL, tries INTEGER NOT NULL DEFAULT 0, refused INTEGER NOT NULL DEFAULT 0) WITHOUT ROWID;
-- Every address foxsync has put (or is putting) on the login list and not taken off again, whatever became of its
-- invitation. Written before the call to Cloudflare: a call that is cut off must not look like an entry made by hand.
CREATE TABLE access_list_ours (email TEXT PRIMARY KEY) WITHOUT ROWID;
-- One line for every mail handed to the mail server, for the limits. No address. Deleted after a day.
CREATE TABLE mail_sends (id INTEGER PRIMARY KEY, at INTEGER NOT NULL);
CREATE INDEX mail_sends_at ON mail_sends (at);
-- What the invitations keep between runs (one row): the site address that goes into the mail, the lease of the login
-- list's job, why the list is held, and the numbers of the last comparison with it.
CREATE TABLE invite_state (
  id INTEGER PRIMARY KEY CHECK (id = 1), origin TEXT,
  list_lease INTEGER, list_error TEXT, list_next_at INTEGER, list_used INTEGER, list_missing INTEGER, list_checked_at INTEGER
);
INSERT OR IGNORE INTO invite_state (id) VALUES (1);
