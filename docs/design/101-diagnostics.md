# 101. Diagnostics

Bugs were found when the owner noticed them and pasted output by hand. With this module a computer of an account that
said yes reports which step failed and how often, so the developer sees "this computer failed 14 times at this step".
It replaces the temporary channel of section 18, which sent scrubbed error texts; nothing here sends text at all.

## Consent

One rule above all: when it cannot be established that there is a yes now, nothing is sent and nothing is stored.

- One answer per account: "Send diagnostics" or "Don't send", nothing preselected. Asked as a step of the first setup
  (app and terminal; a terminal without a person, as in scripts, is not asked), once on the overview for accounts
  that already exist (app and website), and after `foxsync unlock` on a terminal. Changed any time in Settings or with
  `foxsync diagnostics on|off`.
- Nothing is collected or sent before a yes. A no deletes the account's stored events.
- The server marks each answer (`answered`, the time of it; repeating the same answer keeps the mark). The computer
  files what it collects under server, account and mark, and throws away what is filed under anything else: another
  server, another account, or a yes from before a no it never saw. The server refuses a report with another mark, and
  looks again in the statements that store it, so a no or a removed computer cannot cross a report.
- An answer that could not be saved counts as not answered. The setup offers "Go on, ask me later".
- The administrator has one switch for the whole server (Admin, Diagnostics; on by default). Off: nobody is asked,
  nothing is sent, the setting says so; what is stored stays until it expires.
- The texts of website, app, terminal and README name everything sent, and that the administrator sees it with the name
  of the computer and of the account.

## What is sent

One event, and only these fields (`agent/internal/diag/types.go`, `worker/src/diag/fields.ts`):

| field | value |
|---|---|
| `time` | unix seconds of the last time it happened |
| `version` | foxsync version: numbers, optionally `-b.N` or `-dev` |
| `os` | `linux`, `windows`, `other` |
| `os_version` | up to three numbers (kernel or Windows build), no names |
| `arch` | `amd64`, `arm64`, `arm`, `other` |
| `browser` | `none`, `firefox`, `waterfox`, `chromium`, `chrome`, `brave`, `vivaldi`, `edge` |
| `step` | `start`, `key`, `sync`, `push`, `pull`, `apply`, `first_transfer`, `merge`, `login`, `update_check`, `update_install` |
| `code` | `other`, `crashed`, `offline`, `timeout`, `server_error`, `refused`, `login_refused`, `account_disabled`, `too_old`, `quota`, `disk_full`, `no_permission`, `blocked`, `program_missing`, `program_changed`, `file_missing`, `file_unreadable`, `db_locked`, `db_damaged`, `browser_running`, `changed_meanwhile`, `key_missing`, `bad_download`, `conflict`, `slow` |
| `kind` | conflicts only: `pref`, `bookmark`, `look`, `extension`, `extension-data`, `keyed-json`, `file`, `database` |
| `count` | repeats (or number of files or conflicts) |
| `duration_ms`, `files`, `bytes`, `memory_mb` | rounded to two leading digits |
| `id` | a random number of the queued event and its count, hashed: the server keeps a report sent twice once |

The computer is the one whose login sent the event; its name is looked up when the administrator's page is shown.
The Go types hold numbers and listed values only (`TestEventHoldsNoText`), and the Worker keeps nothing else.
`foxsync diagnostics show` and Settings in the local app show the last events exactly as they were sent.

## Where the events come from

- Each push, pull, apply and first transfer of the engine: failed, a conflict, slower than a minute, files left out. A
  first transfer and a first upload are never "slow": they take as long as the profile is large. One failure is one
  event: a failure that ends a first transfer is reported as that, not also as its push or apply.
- A merge that was committed: the number of new conflicts that need the person, per kind.
- The background sync: cannot start, login refused, key lookup or poll failed, update check or install failed.
  `foxsync update` records its own failures (with `--check` as update_check).
- At its start: the last run ended with a Go crash (`debug.SetCrashOutput`, on only while there is a yes, and only a
  crash from after it; the file's content is never read), a program file differs although the version does not (per file
  name: `foxsync.exe` and `foxsyncw.exe` differ), or on Windows the window-less program is gone.
- `blocked`: Windows reported a virus, or a program was gone right after an update installed it.

Not failures: a stop by the person, an open browser that is waited for, another foxsync program holding the profile.
A process that is killed from outside (power, task manager, out of memory) is not noticed: telling that apart from a
shutdown gives false reports.

## Never in the way of a sync

A queue on disk of at most 50 different events, repeats counted on one. Recording writes one small file and gives up
after 0.1 s if another foxsync program holds the lock (and after 0.1 s of waiting for a file held open on Windows).
Only the background sync sends: beside its rounds, one request at a time, at most every 5 minutes, 10 s limit, waits
doubling up to 6 hours after failures. The next turn is written down before anything leaves; when that fails (full
disk), nothing is sent. What was sent and cannot be taken out of the queue is remembered and not sent again. Right
before sending it asks the server for the answer. While off it only asks every 30 minutes whether that changed (once a
day of a server without the module). A time further ahead than 6 hours is from a wrong clock and is ignored.

## Server

Its own D1 database, binding `DIAG_DB`: answers, switch, events. No migration of the main database; the module
creates its tables and only ever adds. Without the binding the routes answer 404 and nothing is asked, shown or sent.

Limits, per UTC day: a computer 500 events in 300 requests and 5 different versions, an account 2000 events; bodies up
to 32 KiB, 50 events. The administrator's page shows at most 20 versions per group and counts the rest; its switch
shows also when the lists cannot be read. The nightly run deletes events older than 14 days. Events are read by
administrators only; no other route returns one.

Deleted rows can still be brought back with D1 Time Travel for up to 30 days (7 on the free plan). Taking the binding
away also stops the nightly cleanup: delete the database then.

Removing or blocking a computer deletes its events.

Merged accounts: on only if both had said yes, and then the events move along; one no means no; otherwise it is asked
again; without a yes of both, the events of both are deleted. An answer counts only for the sign-in addresses the
account had when it was given (a hash of them is stored with it). A merge changes them, so when this database cannot
be written at that moment the merge still works and nobody sends until somebody answers again. Adding an address to
an account asks again for the same reason. Deleting an account for good (section 95) calls `forgetAccount`, which removes
its events, answers and day counts, also those of accounts merged into it and of its computers; when this database
does not answer, the deletion fails at that step and is tried again like any other.

Old computers with a new server, and new computers with a server without the module (404), work as before.

## Removing the module

1. `agent/internal/diag/`, `agent/internal/api/diag.go`, `engine/diag.go`, `daemon/diag.go`, `localui/diag.go`,
   `cmd/foxsync/diag.go`, `agent/scripts/e2e-diagnostics.sh`; the compiler then names every call (one line each).
2. `worker/src/diag/`, `worker/src/routes/diag.ts`, `worker/test/workers/diag{,-limits}.test.ts` and the calls in `index.ts`,
   `accountsAdmin.ts`, `auth.ts`, `devicesAdmin.ts`, `accountDelete.ts`, their `diag.*` actions in `auditActions.ts`;
   `DIAG_DB` in `env.d.ts`, `wrangler.toml`, `vitest.config.ts`.
3. `ui/src/diagApi.ts`, `ui/src/views/Diagnostics.tsx`, `views/admin/Diagnostics.tsx`, `ui/src/diagWords.ts` and their uses in
   `Setup`, `Overview`, `Settings`, `views/admin/index.tsx`.
4. Delete the `foxsync-diag` database. Computers that still have the module get 404 and stay quiet.
