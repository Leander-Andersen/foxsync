## 13. Profile groups in discovery (2026-12)
- Waterfox 6 / Firefox 138+ "profile groups" (selectable profiles) are not all in `profiles.ini`: the group store
  `<root>/Profile Groups/<storeID>.sqlite`, table `Profiles(id, path, name, ...)`, is the authority. Discovery reads every
  StoreID named in `profiles.ini` plus every `Profile Groups/*.sqlite` present; only columns `id`, `path`, `name` are used.
  A row's `path` is resolved relative to the root unless absolute, deduplicated against ini entries by resolved directory,
  and rows whose directory is missing are ignored (debug log). The group name wins over the ini `Name`; `group` (store id)
  is in the model/JSON and the GROUP column of `foxsync profiles`. Default stays ini/Install-default only.
- The store is never opened in place (a WAL-mode open can create/modify `-wal`/`-shm`, a checkpoint rewrites the file, and
  `immutable=1` would ignore a non-empty `-wal`). It is copied (plus a non-empty `-wal`, never the `-shm`) to a private temp
  dir and the copy is read. Tests assert the root is byte-identical afterwards.
- Group profiles link and sync exactly like ini profiles (they are plain directories). `Profile Groups/` and
  `toolkit.profiles.*` stay excluded. `variant create` / `open` keep writing a classic `profiles.ini` entry in the other
  browser's root and never write into any group store.
- `foxsync profiles` does no network I/O. The lock-owner check no longer does a DNS lookup of the hostname (the pure-Go
  resolver could stall tens of seconds when the lock IP was not a local interface address); it uses interface addresses and
  `/etc/hosts` only.
- A mapping whose logical profile was deleted on the server is reported ("deleted on the server") by status/sync/daemon
  instead of failing the command; `foxsync link --unlink <profile>` removes the mapping.

