## 95. Deleting an account completely

An administrator can delete an account with everything the server holds about it. It cannot be undone. Website only:
there is no command line route, so that a stolen login of an administrator's computer cannot erase people.

### Refused when in doubt (409)

`own_account` (the one asking holds an address of it), `bootstrap_admin` (it holds an address from
`BOOTSTRAP_ADMINS`), `last_admin` (the one asking is not an administrator any more, so none might be left),
`start_over_running`, `confirm_mismatch`. What is typed must be one of the account's addresses (the account name only
for an account without an address). All of this, the addresses being unchanged included, is checked again in the one D1
batch that starts the deletion. A second request returns the same deletion. A merge is one batch, so there is no half
merged account; merge, attach, approve and enable refuse an account with `deleting_at`.

### What happens

1. **At once**, in that batch: the account is disabled, its computers are removed, every login, approval, address,
   administrator right, sign-up request and invitation goes, the addresses foxsync itself put on the login list are
   noted in `access_list_removals`, and an audit line is written. Only here is anything deleted *by address*, so the
   same person can be invited again immediately, as a new account.
2. **In steps**, driven by the page and the ten-minute cron: the profiles (tombstoned and removed as in section 93;
   each profile's Durable Object forgets everything and refuses from then on), the files (as a start over takes them: a
   file another account holds too stays with that account), the audit lines, every other row.
3. **20 minutes later** everything keyed by the account, its computers and profiles once more, for what a request wrote
   that was let in before (an access token lives 15 minutes). Then the account row goes.

Each step can stop anywhere and run again; one runner at a time (a lease). A failure is shown with its step and tried
again by the next run.

The computers of the account get the same answers as a computer that was removed (401, `invalid_refresh_token`), so
programs from 0.11 on show what they show then. Nothing on them is touched: browser profiles, the key and foxsync's
local copies stay.

### What stays, and for how long (for the privacy page)

| what | what it holds | how long |
|---|---|---|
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

### A new table

`accountDelete.ts` exports `TABLES`: every table of the database with its deletion step, or why it stays.
`test/workers/account-delete.test.ts` reads the schema and fails for a table that is missing there, or for a column
naming an account, computer, profile, key or address that the entry leaves out; and it fails when its test account has
no row in a table that is meant to be emptied.

### API

`GET /app/api/admin/accounts/:id/deletion-preview`, `POST .../accounts/:id/delete {confirm}` -> 202 `{deletion_id}`,
`GET .../deletions[?state=]`, `GET .../deletions/:id`, `POST .../deletions/:id/run` (works for up to 20 seconds).
Vendor documentation: D1 limits and Time Travel (developers.cloudflare.com/d1/platform/limits/), Durable Object
`deleteAll()` (developers.cloudflare.com/durable-objects/api/sqlite-storage-api/).

Tests: `worker/test/workers/account-delete.test.ts`, `agent/scripts/e2e-accountdelete.sh`.
