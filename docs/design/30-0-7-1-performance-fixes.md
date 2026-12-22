## 30. 0.7.1 performance fixes

Source: the 0.7.0 performance review (findings PF-1 ... PF-15). This section records what 0.7.1 changed on the agent
side. Not done here (owner list): PF-5 (head reads through the DO), PF-6 (content-defined chunking), PF-8 (apply path
does the same work up to three times), PF-9 (D1 `snapshot_blobs` growth), PF-15 (lazy-loaded GUI views), and any
policy decision about what the common layer should hold (PF-3 beyond showing the sizes).

Benchmarks: `agent/internal/snapshot/perf_test.go`, gated by `FOXSYNC_PERF=<dir>` (the dir holds or receives a synthetic
125 MiB profile: a 44 MiB places-like DB, a 59 MiB extension IDB DB, a 21 MiB XPI, 300 small files), run with
`go test ./internal/snapshot -run X -bench PushRound`. Test box: Xeon E5-2680 v4 (about 2-4x slower than a laptop CPU).
Numbers are for one "nothing changed" push round (stage + hash both layers):

| | 0.7.0 | 0.7.1 |
|---|---|---|
| PF-2 only (hash buffer reuse) | 2.34 s, 2.54 GB allocated | 1.35 s, 18 MB |
| PF-2 + PF-14 (raw copy of closed SQLite), full stage, no index | 2.34 s | 1.05 s, 18 MB |
| PF-1 index, files unchanged (stage with index + hash) | 2.34 s | 13 ms, 0.7 MB |
| PF-1 "nothing changed" stat walk (no staging at all) | 2.34 s | 11 ms, 0.3 MB |
| bytes written to `<data>/tmp` per no-change round | 125 MiB | 0 |

### 30.1 PF-2: one hash buffer per layer

`BuildLayer` allocated an 8 MiB buffer per file (2.5 GB of zeroed memory per push on 300 files). It now keeps one buffer
per call, sized to the largest chunk needed so far (small files cost small reads).

### 30.2 PF-1: file index and the "nothing changed" fast path

After every push in which each layer ended as "local == base" (`pushed`, `unchanged` or `behind`) the agent writes
`<data>/index/<hash of mapping key>.json` (0600): per syncable file its signature (device, inode, size, mtime ns, ctime
ns, mode) and, for files that went into a layer, the chunk ids and staged size; per layer the base snapshot id, file
count and bytes; the profile's bookmark tree (so an unchanged `places.sqlite` need not be copied to read it again).

On the next push (daemon every 10 min while running, every 30 min "closed check", CLI):

1. **Stat check.** If the index is *complete* (the last stage had no deferred file, no warning, no skipped file), every
   layer's base is still the recorded base, and a walk of the profile (same policy walk as staging) finds exactly the
   indexed files with identical signatures, no unsafe entry and no `-wal`/`-journal`/`-shm` next to a SQLite file, then
   nothing changed: no staging, no hashing; only the layer heads are read to report `unchanged` or `behind`. Cost: one
   stat walk.
2. **Index-assisted stage.** Otherwise `StageWith` takes the index (`StageOpts.Index`): a file whose signature equals
   its entry is *reused*: not copied, not VACUUMed, not hashed; BuildLayer takes its chunk ids from the index. Always
   processed: `prefs.js` (parsed), `extensions.json` (rewritten and read), `places.sqlite` unless the index kept the
   bookmark tree. A reused file's `ChunkRef` points at the live file when the staged bytes equal it (plain/raw copies);
   if a reused chunk has to be uploaded again (the server lost it) the bytes are read from the live file and verified
   against the chunk id, and a VACUUMed database (no bytes on disk) or a mismatch raises `errStaleIndex`: the index is
   dropped and the push is redone once from scratch.

**What distrusts an entry (full path for that file):** mtime within 2 s of the stage (racy), signature changed while
the file was being staged, a SQLite file with a side file at stage time, a signature that cannot be taken (non-Linux
build: `sigOf` returns false, so nothing is ever reused there). Because ctime is part of the signature, "touch -r"
tricks and same-size same-mtime rewrites are noticed.

**What invalidates the whole index:** another agent version (`snapshot.AgentVersion`), policy content, the profile key,
the platform versions, the profile path or layer set (all in `IndexEnv`), a restore/apply (`RestoreProfile` drops it
before touching files), any push error, any layer ending as `conflict`/`merged`, or a base that differs from the
recorded one (pull, restore, adoption).

**Deferred files (section 16).** A live stage with a locked database defers it exactly as before (the base entry is
carried). Such a stage still writes an index (reuse of other files stays valid) but marks it incomplete, so the stat
check never reports "nothing changed" while a file is waiting to be sent. While a browser runs, its databases have a
`-wal`, so the stat check normally never fires then; the saving while running is the reuse of everything else
(extensions, XPIs, chrome/, JSON files).

Tests: `snapshot/index_test.go` (a no-change round copies and hashes only the always-processed files and produces
identical manifests; a 1-byte change in a same-size file with a new mtime is detected; different size with the
restored mtime; same size with the restored mtime; side files; new and removed files; racy files; save/load/env),
counted through `snapshot.Stats.Copied/Hashed`. The e2e script `e2e-deferred.sh` checks that a repeated closed
push reports the stat check (`FOXSYNC_TEST=1` makes the engine print one line) and that a same-size edit with a new
mtime is still pushed and reaches the other computer.

### 30.3 PF-14: raw copy of closed SQLite files

A non-live stage copies a SQLite file byte for byte when it has no `-wal`/`-journal`/`-shm` before and after the copy
and its signature did not change meanwhile (723 MB/s against 168 MB/s for `VACUUM INTO`). Anything else, and every
live stage, still goes through `VACUUM INTO`. Consequence: the bytes (so the chunk ids) of an unchanged database differ
between a closed-browser stage (raw) and a live one (VACUUM), so a database that changes costs one extra upload when the
mode flips; unchanged databases are not affected (the index reuses them). A raw copy is not integrity-checked (VACUUM
would have failed on a corrupt page); a corrupt database is already a problem the browser reports.

### 30.4 PF-7 (quick parts): encoders, workers, retry

- `SealBlob` takes a zstd encoder from a `sync.Pool` and uses `EncodeAll` (the container is still `age(zstd(...))`; a
  long-lived shared encoder would pin tens of MB in the daemon, the pool lets the GC free them).
  Measured on one 8 MiB compressible chunk: 17.8 ms and 19.4 MB allocated before, 8.6 ms and 5.1 MB after.
- Missing chunks are sealed and uploaded by `UploadWorkers` (3) goroutines (`engine/upload.go`). The manifest is built
  before any upload, so the order of uploads cannot change it. The first error cancels the others.
- A PUT that fails with 5xx or 429 is repeated after 1 s, 3 s and 8 s (+-25 % jitter); network errors are already
  retried inside the HTTP client (`api.authed`), 4xx never. The merge uploader uses the same retry.

### 30.5 PF-10: policy

Glob matching is now case-insensitive (all kinds), and `PruneDir` compares literal prefixes in lower case. Added
exclude rules (each is a timestamp or poll-state pref that Firefox rewrites by itself; none carries a user choice):

| rule | why it is valueless |
|---|---|
| `pref:browser.safebrowsing.provider.*.nextupdatetime` | when Safe Browsing will next fetch lists; device-local timer (`lastupdatetime` is now caught by the existing `*.lastUpdateTime*` rule, case-insensitively) |
| `pref:services.settings.last_update_seconds` | Remote Settings poll time, rewritten on every poll |
| `pref:services.settings.last_etag` | etag of the last Remote Settings poll |
| `pref:services.settings.clock_skew_seconds` | measured clock difference to Mozilla's server on this device |
| `pref:places.database.lastMaintenance` | when places.sqlite was last maintained |
| `pref:privacy.purge_trackers.last_purge` | when tracker cookies were last purged |
| `pref:browser.sessionstore.upgradeBackup.latestBuildID` | build id of the last session-store upgrade backup; changes on every browser update |

Through case-insensitivity `file:telemetry*` now also catches `Telemetry.ShutdownTime.txt` (rewritten on every exit).
Deliberately **not** touched (owner decision): `.metadata-v2` and all extension storage. Candidates not added because
they could carry value: any `*.lastCheck`-style pref beyond the ones above (needs a look at a real profile).

### 30.6 PF-11: daemon tick

When inotify works the loop wakes every 30 s (`daemon.IdleTick`, never longer than the push/poll/request intervals)
instead of every 5 s; lock and `compatibility.ini` changes still wake it at once. Kept at `Options.Tick` (5 s): without
inotify, with an explicit `--tick`, and in test mode (`FOXSYNC_TEST=1`, so the e2e timer knobs are unaffected). The
effect: a `foxsync pause`/resume from the CLI or tray is noticed within 30 s instead of 5 s.

### 30.7 PF-4 (agent side): fewer requests

- `/api/profiles` (read every 60 s by `RefreshKeys`) already carries every layer head. The engine keeps them
  (`keyState.heads`); `HeadCached` answers from them when they are younger than `min(2 min, poll interval / 2)` and
  asks the server otherwise. Used by the daemon's `headsMoved`, `checkWaiting`, `needsAdoption` and by the variant
  report. Commit, restore and push still read the live head.
- The variant report no longer downloads and decrypts the head manifests every 5 minutes: the conflict count of a
  snapshot is memoised by snapshot id (a manifest never changes) and the report reads the heads once, from the cache.
- The diagnostics resource snapshot is queued at most every 15 min (`daemon.ResourceEvery`); `diag.Flush` only posts when
  something is queued, so an idle daemon no longer posts to `/api/diag` every minute.

Not done (needs a server change, PF-4 remainder): merging sync-config, me, profiles and awaiting-key into one poll.

### 30.8 PF-13: blob cache

After a push the manifest ciphertext just uploaded is written to the local blob cache, so the next push's
`LoadManifest(base)` does not download it. A cache hit refreshes the file's mtime (at most once a day), so
`pruneCache` (30 days) evicts what nothing used, not what is in daily use.

### 30.9 PF-12 (GUI): hidden tabs do not poll

The local GUI's `ui-config.json` watcher and the "Ask my computers to sync" status refresh (4 s) now skip ticks while
`document.hidden`; the watcher checks once when the tab becomes visible again (the overview store already did).

### 30.10 PF-3 (quick part): sizes per extension

`foxsync inspect` prints, per layer, the extension totals (XPI, storage) and one line per extension, heaviest first,
with the add-on's own name when its `extensions.json` entry has one, XPI size, storage size and storage file count. The
GUI's Extensions table has a Size column (add-on and storage) and is sorted by size. No exclusion changed: the owner
decides after looking at the numbers.

