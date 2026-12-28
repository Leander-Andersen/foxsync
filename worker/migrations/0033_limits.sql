-- What an account keeps about itself when the time limits take lines and rows away (design section 117): addresses and
-- merged accounts that only old log lines named, and computers whose row is gone. All go with the account row.
ALTER TABLE accounts ADD COLUMN former_addresses TEXT;
ALTER TABLE accounts ADD COLUMN former_accounts TEXT;
ALTER TABLE accounts ADD COLUMN former_computers TEXT;
-- The one-time code a person has mailed to themselves before deleting their own account. Only a keyed hash of it.
-- `sent` holds the times of the mails of the last hour, for the limit.
CREATE TABLE self_delete_codes (
  account_id TEXT PRIMARY KEY,
  hash       TEXT,
  expires_at INTEGER NOT NULL,
  tries      INTEGER NOT NULL DEFAULT 0,
  sent       TEXT NOT NULL,
  created_at INTEGER NOT NULL
);
