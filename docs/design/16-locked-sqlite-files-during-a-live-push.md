## 16. Locked SQLite files during a live push (2026-12)

Firefox keeps some databases (`content-prefs.sqlite` for certain, possibly `permissions.sqlite`, `storage-sync-v2.sqlite`) in exclusive locking mode while it runs, so even a read-only `VACUUM INTO` gets SQLITE_BUSY. A busy file must not fail the whole profile.

- While the profile is in use, a SQLite file that is still busy after a short wait (500 ms per file, about 2 s in total per snapshot) is *deferred*: it is never copied raw. The manifest keeps the base snapshot's entry for it unchanged (same chunk ids, nothing uploads), or, if the base has no entry, omits the path.
- A carried entry is "unchanged" for sameAsBase, Stabilise and the 3-way merge, so deferral produces neither a commit nor a conflict. Absence is a deletion, which is why the base entry is carried instead of dropped; an omitted path was never in the base, so there is nothing to delete. For `places.sqlite` the base bookmarks are carried too.
- No format change: there is no deferred marker in the manifest. The deferred list lives only in the result of the push (`LayerResult.Deferred`): CLI line `deferred (browser holds a lock; sent when the browser closes): ...` once per profile, `deferred` arrays in the local GUI job result, one info log line (count only, no file names) in the daemon, and in `status --changes`.
- A closed profile keeps the old behaviour: the normal 10 s timeout and a real error. The daemon's final push after browser exit runs closed, so it includes the previously deferred files. Edits made to such a file while the browser runs reach the server only then (or at the next push after the lock is released).
- Tests: `agent/internal/snapshot/deferred_test.go`, `agent/internal/merge/deferred_test.go`, `agent/scripts/e2e-deferred.sh`.

