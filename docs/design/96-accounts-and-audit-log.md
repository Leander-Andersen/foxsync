# 96. Accounts, sign-up requests and the audit log with many people

With some hundred people an administrator has to find one of them, and one line in a long log.

## Lists

`GET /app/api/admin/accounts?q=&state=&sort=&limit=&cursor=` and `.../signups?status=&q=&limit=&cursor=` (paging.ts).

- Every word of `q` must be in the account's name or in one of its addresses; `%` and `_` are ordinary characters.
- `state`: active, disabled, deleting. `sort`: name (default), created, storage, seen.
- Keyset paging. Sorted by name or creation nothing is shown twice or left out. `storage` and `seen` change while one
  reads: an account that moves up past the page boundary between two pages is then not on the later pages.
- Names sort in Norwegian order: æ, ø, å after z.
- A request without `limit` answers as before 0.13 (pages that are still open), with fields added.
- `bytes` and `used_bytes` are the running counter, which the nightly job corrects.

## The audit log

`GET /app/api/admin/audit?q=&action=a,b&person=&account=&from=&to=&limit=&before=`; `from` and `to` are milliseconds,
both included. `.../audit/actions` lists the actions with their names (auditActions.ts). `auditStmt` takes only listed
actions; lines written with their own SQL are checked by a test. An action that is not listed shows by its raw name.

- `account`: what was done to it, its addresses, computers, profiles, keys and accounts merged into it, and what was
  done from them.
- `person`: part of the actor or target, and the same as `account` for every account with a matching address.
- `total` is counted up to 10,000 (`total_more`).

What is read for a page (D1 bills rows read; measured with 50,000 lines):

| Filter | Lines read |
|---|---|
| none, action, account, person that matches many | about one page (and the count, up to 10,000 or the matches) |
| time range | the lines in the range |
| text search, or a person that matches few, without an action or account | every line in the time range, up to the whole log |

The pages should therefore start with the last 90 days.

## The pages

Search and filters are part of the address (`views/admin/filters.ts`). The audit page starts with the last 90 days,
says so and offers all time. Lines are read in words (`views/admin/auditText.ts`, unit tested): the action's name, names
instead of ids, the detail as a few words; "Details" holds the raw line. A name in a line filters the log to it.
A table turns into cards when its own column is narrow (two menus take room, so the window width says little).
`agent/scripts/e2e-adminmany.sh` runs the pages with 300 accounts at 360, 768 and 1280 px.

## Command line

`foxsync admin accounts`, `signups` and `audit` read the same lists (`GET /api/admin/...`, computers of an
administrator's account only). They change nothing.

## Accounts that are being deleted

Merge, adding an address, approving a sign-up into the account and enabling it answer 409 `account_deleting`.

D1: [json_each](https://developers.cloudflare.com/d1/sql-api/query-json/), limits (100 bound parameters, LIKE
patterns of 50 bytes) as in https://developers.cloudflare.com/d1/platform/limits/.
