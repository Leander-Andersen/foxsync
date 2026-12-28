# 117. Time limits, and deleting one's own account

## Time limits (worker/src/retire.ts, run by the nightly clean-up)

- **Audit log: 12 months.** Deleted oldest first in batches by the index on `at`, one transaction each. Before a line
  goes, what deleting an account reads from old lines is noted on the account row: `former_addresses` (from
  identity.attach/detach, signup.approve, invite.accept) and `former_accounts` (from account.merge); a key registration
  goes to `key_signs`. The other readers of the log only look at recent lines (rate limits) or show what is there.
- **Removed computers: 90 days.** The row goes with its tokens, pairing requests, wrapped keys, key votes and signs,
  reports, hardware fingerprints and health. Its id is noted in `accounts.former_computers`, so that the audit filter,
  the download of one's data and account deletion still find its lines. Versions, `created_by` of keys and log lines
  keep the id; pages show "a removed computer".
- **A blocked computer stays** (with what hangs on it) as long as it is blocked: the block itself would work without the
  row (it has its own copy of the parts), but it is shown and lifted through it.

## Deleting one's own account

- Server setting `self_delete`, off unless an administrator switches it on (Admin, Privacy; `foxsync admin self-delete`).
  Off: Settings says whom to ask, and the server answers 403.
- Website only, for the signed-in person's own account: no id is taken. They have a code mailed to the address they are signed in
  with, type it and their address, and hold the button.
  It is the deletion of section 95 (`accountDelete.ts`), started in the request and finished by the jobs cron.
- **The code** (`deleteCode.ts`): a signed-in browser is not enough, as Access can renew a sign-in silently. 8 random
  digits, only an HMAC under SETTINGS_KEY stored, bound to the account and this purpose, 10 minutes, one use, ends after
  5 wrong tries, 3 mails an hour; the row goes with the account or after a day.
- The switch can be turned on only when mail is set up. If mail is removed later, nobody can delete themselves and
  Settings says so.
- Refused: the only administrator, an administrator named in the configuration, a start over under way.
- A computer's login cannot delete: there is no device route for it. `foxsync account delete` opens the website.
- The log line and the deletion note name `deleted:<id>` from the start, never the address.
