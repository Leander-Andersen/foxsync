## 4. Concurrency and collision detection

Server side, every commit goes through the profile's Durable Object (one DO per
logical profile, **EU jurisdiction**), which makes it an atomic compare-and-swap:

`POST /api/profiles/:pid/layers/:layer/commits {base, snapshot}` succeeds only if
`base == current head`. Otherwise **409 Conflict** with the current head id.

Agent side, each device stores per (profile, layer) its `base` = last snapshot it
synced. On 409, or when it finds the remote head has moved, it runs a **3-way merge**
(base, local, remote) and commits the result with `parent = remote head`,
`merge_parent = local snapshot`:

| Data | Merge rule |
|---|---|
| prefs | per key 3-way; both changed → later server-time wins, loser recorded as a conflict |
| bookmarks | per guid 3-way; deletes are tombstones; both changed → later `lastModified` |
| extensions | per id 3-way (install/remove/version/enabled/storage) |
| keyed JSON (`containers.json`) | per entry 3-way |
| history | union of visits (append-only) |
| opaque files | one side changed → take it; both changed → later mtime wins, other kept as a conflict entry |

Every conflict entry (both sides kept, inside the merged snapshot's metadata) shows up
in the GUI with "keep other side". **Stale uploads cannot clobber**: a device that
comes back after months has an old `base`, so its upload is a merge, and only fields it
actually changed since its base win.

Two instances active at the same time (decided here): each agent pushes periodically
while its browser runs (SQLite online backup for DBs; `prefs.js` read as-is) and on
browser exit. Remote changes are merged into the remote head immediately, but are
**applied locally only when that browser is closed** (Firefox overwrites profile
files while running). The user gets a desktop notification ("profile X has remote
changes, restart to apply") if `notify-send` is available. Applying is always: wait for
the profile lock to clear → local backup tarball → materialise → update `base`.

