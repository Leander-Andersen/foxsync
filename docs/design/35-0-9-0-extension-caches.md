## 35. 0.9.0 extension caches (PF-3)

Real data (`foxsync inspect`, 0.8.0): the common layer was 110-119 MB per profile, almost all extensions. uBlock Origin's
storage was 75-80 MiB in 21 files, nearly all of it the filter-list cache it downloads and compiles itself.

**Rule kind `extidb:<extension id glob>/<database name>`** (target `exclude` only, validated by the agent and
`policy/schema.json`). It leaves the named IndexedDB database of that extension out of snapshots. Firefox names the files
`<hash><scrambled name>.sqlite` (with `-wal`/`-shm` side files, and `<same>.files/` for large values), where the hash is
`HashString` of the UTF-16 database name in decimal (checked against `webExtensions-storage-local` ->
`3647222921wleabcEoxlt-eengsairo.sqlite`). The agent computes the hash from the name and matches the file-name prefix, so
nothing depends on the scrambled part, and no database is opened. A database name may not start with a digit (it would be
ambiguous with the hash) and the character after the hash may not be a digit or a dot.

The extension id of a storage folder comes from `extensions.webextensions.uuids` in `prefs.js`, read before the walk. An
unknown UUID is never excluded (sync when unsure).

First entry: `uBlock0@raymondhill.net` / `uBlock0CacheStorage`. From uBlock Origin's source: that database holds only
`cache/*` (downloaded and compiled lists, selfie), `assetCacheRegistry`, `assetSourceRegistry` and the compiled/selfie
magic numbers. User settings, selected lists, imported list URLs and the user's own filters (`user-filters`, saved with
`vAPI.storage`) are in `storage.local` (`webExtensions-storage-local`), which still syncs.

**Restore.** Nothing in a restore requires the excluded files: they are simply not in the manifest, and the extension
rebuilds the cache on first start. A restore never deletes a cache the device already has (the usual "remove files the
snapshot does not list" sweep skips excluded files), and a snapshot from an older agent that still carries the cache does
not write it back. Excluded files are not read, so they are never a local change.

**`foxsync inspect`** lists, from the local profile folder, the excluded storage per extension as
`skipped (cache) <size> in <n> file(s): <database>`. The numbers are local (excluded files are in no manifest).

Compatibility: an agent older than 0.9.0 that fetches this policy cannot parse the new kind and falls back to its cached
or embedded policy, so it keeps syncing the cache until it updates. Snapshots already containing the cache stay until pruned.

