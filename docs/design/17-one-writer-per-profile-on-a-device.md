## 17. One writer per profile on a device (2026-12)

The daemon and a hand-run `foxsync push` on the same device raced on a never-synced profile: both saw base "none", one committed, the other got a 409 against the device's own snapshot and reported a conflict.

- `State.LockProfile` is an flock on `profile-<hash>.lock` in the data dir (one per logical profile and path). `PushProfile`, `PullProfile`, `RestoreProfile` and `SyncProfile` take it (re-entrant through the context, so Sync/Resolve calling Push/Restore do not deadlock). Waiting up to 90 s; the CLI prints "background sync is working on this profile, waiting...". Bases, pulled and applied marks are read from disk after the lock is taken.
- The small json state maps (`bases.json`, `pulled.json`, `applied.json`, `times.json`) are updated under a short blocking lock (`kv.lock`) plus atomic replace, so two processes touching different profiles cannot drop each other's update.
- Defensive: on a 409 where every snapshot from the remote head back to our base (or the root, when the base is none) was committed by this device as a plain commit, the head is our own work. If its manifest equals what we would push it is adopted as the base ("unchanged ... adopted snapshot"); otherwise our state is committed on top of it. Any other 409 goes to the merge as before.
- Tests: `internal/state/lock_test.go`, `scripts/e2e-concurrent.sh` (daemon + 3 CLI pushes on a never-synced profile, the waiting message, and base-lost adoption).

