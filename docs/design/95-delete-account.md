## 95. Deleting an account completely

An administrator can delete an account with everything the server holds about it. It cannot be undone. Website only:
there is no command line route, so that a stolen login of an administrator's computer cannot erase people.

### Refused when in doubt (409)

`own_account` (the one asking holds an address of it, or held one earlier), `bootstrap_admin` (it holds an
address from `BOOTSTRAP_ADMINS`), `last_admin` (the one asking is not an administrator any more, so none might be left),
`start_over_running`, `confirm_mismatch`. What is typed must be one of the account's addresses (the account name only
for an account without an address; names are compared in the same Unicode form, and an empty answer confirms
nothing). All of this, the addresses being unchanged included, is checked again in the one D1
batch that starts the deletion. A second request returns the same deletion. A merge is one batch, so there is no half
merged account; merge, attach, approve and enable refuse an account with `deleting_at`.

### Earlier addresses

An address the account had before is this person's too. They are found in the audit log (address added or removed,
sign-up approved, invitation used; accounts merged into this one included) and in the account's invitations. Left
alone: one another account holds now, one that waits for its own invitation, and a bootstrap administrator's. The
preview lists them (`former_addresses`), so that the administrator sees an address that was attached by mistake before
deleting. What goes for a present address goes for them, administrator rights included.

Administrator rights go by address, with or without an account. Removing an address from an account therefore takes
none away; the answer says `still_admin: true` so the page can say it.

### Invitations

Only this person's addresses are taken out. An invitation that also names another account's address stays as that
one's (with the note that foxsync put it on the login list); somebody else's invitation that names this person as
second address loses only that. A note that Cloudflare refused one of these addresses goes too. What foxsync wrote down
as its own on the login list (`access_list_ours`) is queued for removal as well, also when no invitation remembers it;
the row goes with the entry.

### What happens

1. **At once**, in that batch: the account is disabled, its computers are removed, every login, approval, address,
   key, administrator right, sign-up request and invitation goes, the addresses foxsync itself put on the login list are
   noted in `access_list_removals`, the files are listed (`key_reset_blobs`), and an audit line is written. Only here is
   anything deleted *by address* or *by key id*, so the same person can be invited again immediately, as a new account,
   and a computer connected with the old recovery key can make the same key id the new account's first key. Later steps
   delete by the account, its computers and its profiles, and only what no other account owns.
2. **In steps**, driven by the page and the ten-minute cron: the profiles (tombstoned and removed as in section 93;
   each profile's Durable Object forgets everything and refuses from then on), the files (as a start over takes them: a
   file another account holds too stays with that account; the profile step leaves them to this one), the audit lines
   (those that name the account by id, in any field, lose their detail), every other row.
3. **20 minutes later** everything keyed by the account, its computers and profiles once more, for what a request wrote
   that was let in before (an access token lives 15 minutes). Then the account row goes.

Each step can stop anywhere and run again; one runner at a time. The lease is renewed before every slice, a run looks
at its time between slices (also within one profile), and a runner whose lease went to another writes nothing more.

`done` means the files are gone from the storage (or belong to somebody else too). If the storage fails, the marks are
given back, so the same files can be uploaded again meanwhile, and the step is tried again. A failing deletion shows
`state: failed`, its `error_code` and `retry_at`; the cron waits 5 minutes, then twice as long each time, up to 6
hours, and takes the others first. The page's run button tries at once.

Every write of an administrator looks in its own batch whether the one asking is still one, and every request of the
website looks up the caller again after its body has arrived: a request held open gives nothing back.
That holds for the command line's routes too. `test/workers/admin-writes.test.ts` walks every administrator route that
writes and fails for a new one without the check (`asAdmin` in `admins.ts`).

The computers of the account get the same answers as a computer that was removed (401, `invalid_refresh_token`), so
programs from 0.11 on show what they show then. Nothing on them is touched: browser profiles, the key and foxsync's
local copies stay.

### What stays, and for how long (for the privacy page)

| what | what it holds | how long |
|---|---|---|
| blocks of its computers (section 99) | keyed hashes of hardware, the id of a computer that no longer exists, when, and who blocked; **not** the account, its name or address, or the reason; the computers a block lets in likewise | until an administrator lifts the block |
| the note that a deletion took place | a random id, when, the numbers of addresses, computers, profiles, versions, files and bytes, and the administrator who asked | kept |
| older audit lines by the person | action and time; who is `deleted:<id>` | as long as the audit log (today without limit) |
| older audit lines about the person | action and time; target `deleted:<id>`, no details | the same |
| "deleted by" and "changed by" fields of server settings, if the person was an administrator | `deleted:<id>` | until changed |
| addresses still to take off the login list | the address | until it is off the list |
| the database's restore points (Cloudflare D1 Time Travel) | everything as it was | up to 30 days |
| what the login service in front of the site logs (Cloudflare Access) | not held by foxsync | Cloudflare's own periods |

A file uploaded in the very moment of the deletion belongs to nobody afterwards and is removed by the daily cleanup
within two days. A Durable Object keeps one mark that it was purged, under the id of a profile that no longer exists
anywhere. The line about the deletion itself names the deletion id and numbers only.

**After restoring the database** from a restore point, deletions made since then are undone and have to be made again.
Note the ids in the note table before restoring.

A block is the server's and stays: deleting somebody does not let their computer back in. It is listed on the Devices
page as a deleted account's and can be lifted there (section 99). What the computers sent about their hardware and the
account's refused connections are removed.

### Before rolling the Worker back

The previous Worker (0.12.0-b.6) does not know about deletions: nothing moves one on, and it would merge, enable or add
addresses to an account that is being deleted.

- Look first: `SELECT COUNT(*) FROM account_deletions WHERE state <> 'done'`. Roll back only when it is 0; else let the
  deletions finish (the page's run button, or the cron).
- If it was rolled back all the same: do not merge into or from, attach, approve into or enable accounts with
  `deleting_at` set.
- If an account was merged all the same, what moved was not deleted: the job leaves alone what another account owns,
  ends, and says `merged_away: true`. Delete those profiles in the account that has them now. Its keys were removed at
  the start and did not move; the moved profiles open with a computer or recovery key that still has the old key.
- An address the old Worker added to such an account, or a sign-up it approved into it, is removed with it when the
  new version is back.
- The ten-minute cron (`*/10 * * * *`) belongs to the new version. The previous Worker does its whole nightly work on
  every cron it gets, and Cloudflare's pages on rollbacks and cron triggers do not say that a rollback removes one:
  after rolling back, look under the Worker's Settings, Triggers, and delete that cron.

### A new table

`accountDelete.ts` exports `TABLES`: every table of the database with its deletion step, or why it stays.
`test/workers/account-delete.test.ts` reads the schema and fails for a table that is missing there, or for a column
naming an account, computer, profile, key or address that the entry leaves out; and it fails when its test account has
no row in a table that is meant to be emptied.

### API

`GET /app/api/admin/accounts/:id/deletion-preview` (`former_addresses`), `POST .../accounts/:id/delete {confirm}` -> 202 `{deletion_id}`,
`GET .../deletions[?state=]`, `GET .../deletions/:id`, `POST .../deletions/:id/run` (works for up to 20 seconds).
A deletion also answers `tries`, `retry_at`, `files_waiting`, `merged_away`. Error codes: `storage_unavailable`,
`conflict_retry`, `internal`. `DELETE .../accounts/:id/identities/:email` answers `still_admin`.
Vendor documentation: D1 limits and Time Travel (developers.cloudflare.com/d1/platform/limits/), Durable Object
`deleteAll()` (developers.cloudflare.com/durable-objects/api/sqlite-storage-api/).

Tests: `worker/test/workers/account-delete*.test.ts`, `agent/scripts/e2e-accountdelete.sh`.
