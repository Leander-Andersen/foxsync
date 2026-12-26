# 101. Diagnostics

Bugs were found when the owner noticed them and pasted output by hand. With this module a computer of an account that
said yes reports which step failed and how often, so the developer sees "this computer failed 14 times at this step".
It replaces the temporary channel of section 18, which sent scrubbed error texts; nothing here sends text at all.

## Consent

- One answer per account: "Send diagnostics" or "Don't send", nothing preselected. Asked as a step of the first setup
  (app and terminal; a terminal without a person, as in scripts, is not asked), and once on the overview for accounts
  that already exist (app and website). Changed any time in Settings or with `foxsync diagnostics on|off`.
- Nothing is collected or sent before a yes. A no deletes the account's stored events.
- The administrator has one switch for the whole server (Admin, Diagnostics; on by default). Off: nobody is asked,
  nothing is sent, the setting says so; what is stored stays until it expires.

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

The computer is the one whose login sent the event; its name is looked up when the administrator's page is shown.
The Go types hold numbers and listed values only (`TestEventHoldsNoText`), and the Worker keeps nothing else.
`foxsync diagnostics show` and Settings in the local app show the last events exactly as they were sent.

## Where the events come from

- Each push, pull, apply and first transfer of the engine: failed, a conflict, slower than a minute, files left out.
- A merge: the number of new conflicts that need the person, per kind.
- The background sync: cannot start, login refused, key lookup or poll failed, update check or install failed.
- At its start: the last run ended with a Go crash (`debug.SetCrashOutput`; the file's content is never read), the
  program file differs although the version does not, or on Windows the window-less program is gone.
- `blocked`: Windows reported a virus, or a program was gone right after an update installed it.

A process that is killed from outside (power, task manager, out of memory) is not noticed: telling that apart from a
shutdown gives false reports.

## Never in the way of a sync

A queue on disk of at most 50 different events, repeats counted on one. Recording writes one small file and gives up
after 0.1 s if another foxsync program holds it. Only the background sync sends: between two rounds, at most every 5
minutes, 10 s limit, waits doubling up to 6 hours after failures. Right before sending it asks the server for the
answer, so a no given elsewhere stops it. While off it only asks every 30 minutes whether that changed (once a day of
a server without the module).

## Server

Its own D1 database, binding `DIAG_DB`: answers, switch, events. No migration of the main database; the module
creates its tables and only ever adds. Without the binding the routes answer 404 and nothing is asked, shown or sent.
Per computer and day at most 500 events in 300 requests; bodies up to 32 KiB, 50 events. The nightly run deletes
events older than 14 days. Events are read by administrators only; no other route returns one.

Removing a computer deletes its events. Merged accounts keep the events and the answer if both had given the same,
else it is asked again. `forgetAccount` is ready for deleting an account for good (nothing does that yet).

Old computers with a new server, and new computers with a server without the module (404), work as before.

## Removing the module

1. `agent/internal/diag/`, `agent/internal/api/diag.go`, `engine/diag.go`, `daemon/diag.go`, `localui/diag.go`,
   `cmd/foxsync/diag.go`, `agent/scripts/e2e-diagnostics.sh`; the compiler then names every call (one line each).
2. `worker/src/diag/`, `worker/test/workers/diag.test.ts` and the calls in `index.ts`, `admin.ts`, `auth.ts`;
   `DIAG_DB` in `env.d.ts`, `wrangler.toml`, `vitest.config.ts`.
3. `ui/src/diagApi.ts`, `ui/src/views/Diagnostics.tsx` and their uses in `Setup`, `Overview`, `Settings`, `Admin`.
4. Delete the `foxsync-diag` database. Computers that still have the module get 404 and stay quiet.
