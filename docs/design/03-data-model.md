## 3. Data model

### Logical profile, variants, layers
- **Logical profile** `P`: id (ULID), display name (plaintext metadata), created_at.
- **Layers** of `P`: `common`, `firefox`, `waterfox`. Each layer is an independent chain
  of snapshots with its own head.
- **Variant** = a browser's materialised view of `P` = `common` + its native layer.
  `P` has 1..2 variants. A variant on a device maps to one local profile directory.
- **Linked duplicate.** When a Waterfox-only profile is opened from Firefox (via the
  GUI "open in Firefox", or detected — see §6.4), the agent creates the `firefox`
  variant: a new Firefox profile dir registered in Firefox's `profiles.ini` with the
  same name, filled from `common`, with an empty `firefox` layer. From then on both
  variants share `common`; Waterfox-only data stays in `waterfox`, Firefox-only data in
  `firefox`. Same in reverse.

### What goes in which layer
Classification is driven by `policy/default.json` (ordered rules, first match wins),
served by the Worker and embedded in the agent as fallback. Rule kinds:
`pref:<glob>`, `file:<glob>`, `ext:<id-glob>`, `extidb:<id-glob>/<database name>` (section 35); target
`common` | `native` | `exclude`.

`common` holds browser-neutral, *normalised* data (never raw SQLite files):
- `prefs` — map name → value, prefs not matched as native/excluded (e.g. `waterfox.*` is
  native; `app.update.*`, `toolkit.telemetry.*`, printer/gfx/device-specific prefs are
  excluded).
- `bookmarks` — JSON tree keyed by Places `guid`, with `lastModified` and tombstones.
- `extensions` — per extension id: version, XPI blob, enabled state, private-browsing
  permission, storage blobs. Extension storage dirs are keyed by the per-profile UUID in
  `extensions.webextensions.uuids`; the agent remaps UUIDs on materialise. An extension
  goes to `common` only if its manifest is compatible with both browsers' versions,
  otherwise to the native layer. Named rebuildable cache databases of an extension are
  left out (uBlock Origin's filter-list cache, section 35); everything else in its storage syncs.
- raw files: `user.js`, `chrome/**`, `containers.json`, `handlers.json`.

Native layer holds everything else that is synced: native prefs, history (Places
visits, kept native in v1), `xulstore.json`, `search.json.mozlz4`, native-only
extensions, unclassified files that aren't excluded.

Materialising a variant writes `prefs.js` from common prefs + native prefs, and writes
bookmarks/history into `places.sqlite` row-level by `guid`, **only if the local
`PRAGMA user_version` is a known schema**; otherwise it skips and reports to the GUI.

### Snapshots and blobs
- Snapshot (D1 row, plaintext): `id`, `profile_id`, `layer`, `parent_id`
  (nullable), `merge_parent_id` (nullable), `device_id`, `created_at` (server time),
  `size`, `manifest_blob`.
- **Manifest** (encrypted blob): the layer's normalised content: prefs map, bookmarks,
  extension list, file list `path → {mode, mtime, size, chunks:[blob ids]}`.
- **Blob**: `age(zstd(plaintext chunk))`. Chunks are up to 8 MiB. Blob id =
  hex(HMAC-SHA256(blob_key, plaintext)): dedupes identical content without leaking hashes
  of known files. Stored in R2 at `blobs/<id[0:2]>/<id>`.
- Retention: keep every snapshot for 30 days, then daily for 1 year (policy-tunable).
  GC of unreferenced blobs is a Worker cron job.

