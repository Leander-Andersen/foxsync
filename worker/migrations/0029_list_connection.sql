-- foxsync D1 schema v29: the login list connected from the admin page (0.13). Additive only; a Worker from before this
-- migration ignores all of it and keeps using the three Worker secrets.

CREATE TABLE access_list_link (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  -- connected on the page: the sealed token and what it was given for. All NULL: not connected there.
  token_box TEXT, cf_account TEXT, list_id TEXT, list_name TEXT, token_expires_at INTEGER,
  -- which list access_list_ours and access_list_removals speak of (from the page or from the secrets)
  notes_list TEXT, notes_name TEXT,
  updated_at INTEGER NOT NULL DEFAULT 0, updated_by TEXT
);
INSERT OR IGNORE INTO access_list_link (id) VALUES (1);
-- What foxsync put on a list that is not the connected one any more: kept until that list is connected again, or an
-- administrator says to forget it.
-- They go by themselves after 90 days, and at once with the account.
CREATE TABLE access_list_parked (list_id TEXT NOT NULL, email TEXT NOT NULL, list_name TEXT, parked_at INTEGER NOT NULL, PRIMARY KEY (list_id, email)) WITHOUT ROWID;
-- a removal of a deleted account's address is never put aside under an old list
ALTER TABLE access_list_removals ADD COLUMN of_deleted INTEGER NOT NULL DEFAULT 0;
-- Addresses attached to an existing account that still have to go on the login list.
CREATE TABLE access_list_additions (email TEXT PRIMARY KEY, requested_at INTEGER NOT NULL, refused INTEGER NOT NULL DEFAULT 0) WITHOUT ROWID;
