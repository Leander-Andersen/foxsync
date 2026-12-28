-- What an account keeps about itself when the time limits take lines and rows away (design section 117): addresses and
-- merged accounts that only old log lines named, and computers whose row is gone. All go with the account row.
ALTER TABLE accounts ADD COLUMN former_addresses TEXT;
ALTER TABLE accounts ADD COLUMN former_accounts TEXT;
ALTER TABLE accounts ADD COLUMN former_computers TEXT;
