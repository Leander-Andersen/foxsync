## 38. 0.10.0 profile audit and unreadable files

### 38.1 Deleting a profile is audited
`PATCH /app/api/profiles/:pid` (rename, delete, undelete) writes an `audit_log` row per real change in the same D1 batch
as the update: `profile.rename`, `profile.delete`, `profile.undelete`, actor = the signed-in email, target = the profile
id, detail `{name, previous_name, previous_deleted_at}` (rename: `{name, previous_name}`). A guard statement makes the
batch fail with 409 `conflict_retry` if the row changed since it was read, so `previous_*` is always what was replaced.
A repeated delete or an unchanged name writes nothing. The admin Audit log page already lists every row, so no GUI change.

### 38.2 One unreadable file no longer fails the snapshot
A SQLite backup (`VACUUM INTO`) or a copy of one file that fails (the real case: Firefox's `suggest.sqlite` has an index
with its own `i18n_collate` collation, so the backup says "no such collation sequence") is now non-fatal. The file is
recorded as a `DeferredFile` with a `Reason`, so it takes the existing carry-over path: left out of this snapshot, the
base snapshot's entry kept unchanged (never taken for a deletion; without a base entry it is simply absent). Unlike a
locked file it is not "deferred until the browser closes"; it is reported as `skipped <file>: cannot be read (<reason>)`
(`Staged.SkippedFor`, `LayerResult.Skipped`, `engine.SkippedOf`): CLI `warning:` line after push/sync and under the layer
in `status --changes`, `warnings` in the local GUI sync result (shown under the profile in the sync report), a `warn`
line in the daemon log. The file index is not "complete" while a file is skipped, so every sync retries it.

The warnings are remembered per profile and layer in `skipped.json` (state dir; `State.Skipped/SetSkipped`), written by
each push and cleared as soon as the file is read again. Plain `foxsync status` prints them per layer, the local
overview carries them as `skipped` per local profile (the GUI problem list shows "Some files of X could not be read"). The
daemon logs each skipped file once while its error stays the same; a changed error logs again, and a file that recovers
logs one info line (`engine.SkippedChanges`, comparing against the previous push's recorded warnings).

Stays fatal: a missing or unreadable profile folder (checked up front; a vanished root used to look like an empty
profile), `places.sqlite` and `prefs.js` (they carry the bookmark and pref merges; a snapshot without them would lose
bookmarks or prefs on the other devices, so they fail or, if locked, defer as before), and failures of our own staging
area (disk full, stage dir not writable). Tests: `snapshot/skipped_test.go` (corrupt DB and a DB whose index uses a
collation only a child process knew), `e2e-skipped.sh`.

