## 33. 0.8.0 chunking and snapshot references

Source: review findings PF-6 (fixed 8 MiB chunks re-upload too much) and PF-9 (`snapshot_blobs` grows with snapshots x
files, quadratic cron queries), plus the per-account snapshot-row quota (owner decision 2026-12-03: 200,000 rows).

### 33.1 Content-defined chunking (PF-6)

`agent/internal/cdc` is a FastCDC chunker (normalised chunking, level 2, pure Go, no dependency, no CGO). Cut points
depend only on the bytes around them, so inserting or deleting bytes inside a file changes one or two chunks and the
rest keep their ids. The gear table is generated at start-up from a fixed seed with splitmix64 (no randomness, nothing
per account or device), so every device produces the same chunks from the same bytes. `cdc_test.go` pins the table
(SHA-256) and the cut points of a fixed pseudo-random input: if those tests fail, every chunk id in the world changed.

| parameter | value | note |
|---|---|---|
| minimum | 64 KiB | no cut is looked for before it (except the last chunk of a file) |
| average | 256 KiB | masks: 20 bits before the average, 16 bits after it |
| maximum | 2 MiB | well under `crypt.ChunkSize` (8 MiB), the largest chunk any reader accepts |

**Why 256 KiB and not the ~1 MiB the review suggested.** Measured with `go test ./internal/cdc -run Measure -v`
(`FOXSYNC_CDCSTATS=1`; a 22.7 MiB synthetic places-like SQLite database, `VACUUM INTO` before and after each change;
share of bytes in chunks that are new):

| change | fixed 8 MiB (0.7.x) | fixed 1 MiB | FastCDC 256K/1M/8M | **FastCDC 64K/256K/2M (0.8.0)** |
|---|---|---|---|---|
| 30 new places (random url-index keys) + 30 visits + 1 update | 100 % | 60 % | 64 % | **37 %** |
| 200 new visits (append-only table) | 65 % | 12 % | 23 % | **3.5 %** |
| 300 in-place frecency updates | 71 % | 53 % | 56 % | **51 %** |

Two things limit what chunking can do for SQLite. `VACUUM INTO` repacks b-trees, so one insert into a randomly keyed
index shifts the cell boundaries of every later page of that index: those bytes really differ, whatever the chunker.
In-place updates dirty pages spread over the table. What helps both is smaller chunks, and what content-defined cuts add
over fixed small chunks is robustness against shifts that are not page-aligned (JSON and other text files, XPIs,
extension storage), which the unit tests check (`TestShiftResistance`, `TestBuildLayerEditTouchesFewChunks`). The cost of
smaller chunks is more rows and more requests, not more bytes: the compressed size of the same database is 12.08 MiB
with 8 MiB chunks and 12.11 MiB with 64K/256K/2M chunks (+0.3 %). The row cost is what section 33.2 removes: a 150 MiB
profile is about 600 chunks, and an ordinary push adds rows for the chunks that changed only. A first upload of 150 MiB
is about 600 PUTs instead of 19 (three in parallel, section 30.4); R2 class A operations at that count are negligible.

**Compatibility.** Manifests are unchanged (`chunks` is a list of ids; readers concatenate it and check the total size).
An old agent reads new manifests, and a new agent reads old ones. Chunk lengths are not in the manifest: the agent
recomputes them while hashing and keeps them in the local file index (`IndexVersion` 2, field `lens`), which is how
index-reused files still produce `ChunkRef`s with offsets and lengths (section 30.2). Version-1 indexes are ignored once.
Existing profiles re-chunk on the first push after the upgrade: files up to 64 KiB keep their chunk id (one chunk, same
bytes), larger files get new chunk ids and are uploaded once. The merge's own re-chunking of merged text
(`merge.Options.MaxChunk`) is untouched: it still splits at 8 MiB, which readers accept.

### 33.2 Snapshot references as deltas (PF-9)

`snapshot_blobs(snapshot_id, blob_id, dead)` no longer holds the full blob set of every snapshot. It holds *events*:

- `dead = 0` **birth**: the blob is in the snapshot and was not in its *ref parent*'s set.
- `dead = 1` **death**: the blob was in the ref parent's set and is not in the snapshot.

`snapshots.ref_parent` is the snapshot the delta is relative to (the head at commit time, i.e. `parent_id`; unlike
`parent_id` it is re-pointed when snapshots are pruned, so it never names a missing snapshot). `snapshots.ref_base = 1`
marks a *base*: its births are its complete set and chain walks stop there. Every row written before 0.8.0 is a base
(`ref_base` defaults to 1, `dead` to 0), so the previous Worker's rows and this schema agree.

**Invariants** (all tested; `worker/test/workers/refs.test.ts`):

1. *Set.* `set(S)` = births(S) if S is a base, else `set(ref_parent(S))` + births(S) - deaths(S); an unset ref parent
   means the empty set. A snapshot has at most one event per blob.
2. *Exact.* After a commit, `set(S)` equals the blob list the client declared (minus the manifest blob, which the
   snapshot row itself keeps alive): births = declared - set(head), deaths = set(head) - declared.
3. *No dangling.* `ref_parent` is NULL or names an existing snapshot, and every reference row belongs to an existing
   snapshot (rows of a commit that failed half way are the only exception; the weekly orphan sweep deletes them).
4. *Prune preserves sets.* Removing snapshot P folds P's events into each child C (`ref_parent = P`) and re-points C to
   P's ref parent, in the same D1 batch (a transaction) as the delete. A child's own event on the same blob wins
   (`INSERT OR IGNORE`). If P is a base its children become bases (P's births not killed by the child, plus the
   child's births; their deaths are dropped). Deaths moved onto a child whose new ref parent is NULL are dropped as
   pointless. Result: `set(C)` is unchanged for every remaining snapshot, by induction on the ancestor chain.
5. *Referenced = has a birth row.* A blob is in some kept snapshot's set iff some birth row names it: the row sits on
   an existing snapshot (3), which contains the blob (a birth is in its own snapshot's set); conversely a blob in a set
   has the birth that put it there (4 keeps it). The blob GC therefore asks one indexed question
   (`snapshot_blobs_live`, a partial index on `dead = 0`) plus "is it the manifest of an existing snapshot". The tests
   assert this exactly, not as an inclusion: after every random operation the set of birth rows equals the union of the
   kept snapshots' sets.
6. *Heads are never pruned*, and the retention policy is unchanged (everything for 30 days, then the newest per UTC
   day up to 365 days).

Branches (rollback, then a commit on an older snapshot) are handled because the structure is a tree on `ref_parent`: a
snapshot with several children folds into each of them.

**Commit.** `ProfileDO` keeps the blob set of each layer's head in its own SQLite storage (`cur`, with `cur_for` naming
the snapshot it belongs to). A commit diffs the declared blobs against it, writes births and deaths (`INSERT OR IGNORE
... json_each`, 1000 per statement), then the snapshot row (`ref_base = 0`, `ref_parent = head`), the head and the
profile's row counter in one final batch, then updates `cur`. If `cur_for` is not the head (first commit after the
upgrade, rollback) the set is rebuilt from D1 with a recursive walk of the ref chain (`fullSetOf`), which is also what
the tests use as the reference implementation. Rows therefore grow with changes, not with snapshots x files. Estimate: a
profile with 600 chunks changing 40 chunks a day adds about 80 rows a day, about 29,000 rows per layer for 365 daily
keepers, against 600 x 365 = 219,000 for full sets (and about 55,000 for full sets of 150 chunks of 8 MiB).

**Quota.** `DEFAULT_QUOTA_SNAPSHOT_ROWS` (200,000 rows per account) is enforced inside the Durable Object commit. The
counter is `profile_refs(profile_id, n_rows)`: incremented in the commit's final batch, recounted by the cron for
profiles whose rows it changed, created on first use (the first commit counts the profile's existing rows once; the cron
backfills profiles that have none). The account's usage is the sum over its profiles. A refused commit writes nothing and
answers `429 { error: "quota_exceeded", quota: "snapshot_rows", limit, used }`; `profiles.ts` maps the DO's
`snapshot_rows_exceeded` result to `quotaExceeded("snapshot_rows", limit, used)` (the only edit outside `do.ts`/`gc.ts`).
Rows come down again as retention folds and deletes old snapshots. The counter can only drift by a lost update between
the cron's recount and a commit in the same instant; the next recount corrects it.

### 33.3 Cron and migration `0011_snapshot_refs.sql`

The migration adds columns, indexes and two small tables and rewrites no rows (so it is cheap on D1 whatever the data
size): `snapshot_blobs.dead`, `snapshots.ref_parent`, `snapshots.ref_base` (default 1), indexes `snapshots_ref_parent`,
`snapshots_created`, `snapshots_legacy`, `layer_heads_snapshot`, the partial `snapshot_blobs_live` (replacing
`snapshot_blobs_blob`), tables `profile_refs` and `gc_state`. A Worker from before the migration keeps working on the
new schema (it writes full sets, which read as bases); rolling back *after* delta snapshots exist is not supported,
because the old prune would not fold.

**Existing production data** keeps its full reference sets (all bases) and stays correct. The cron converts them
lazily, newest first, 50 snapshots a batch and at most 1000 a run (`convertLegacySnapshots`): a snapshot whose parent
is still a base drops the births its parent has and records the parent's missing blobs as deaths, and becomes
`ref_base = 0` with `ref_parent = parent`. The statements are guarded (both rows must still be bases), so an
interrupted or repeated run changes nothing; sets are unchanged, only the row count drops (a chain of N snapshots
shrinks from N x blobs to about blobs + changes). Only the oldest snapshot of each chain stays a base.

**Cron queries (`gc.ts`)**
- `pruneSnapshots`: candidates in batches of 100, oldest first, from `snapshots_created`. The "newer snapshot on the
  same UTC day" test is a created_at range (`>= day start AND < day start + 1 day`) on `snapshots_layer`, not
  `created_at / 86400000 = ...` on both sides, and "is a head" uses `layer_heads_snapshot`. Each snapshot is deleted
  together with its fold in one batch, so reference rows are never left behind and the old full-table
  `deleteOrphanRefs` scan is no longer part of the daily path.
- `deleteOrphanRefs`: only for rows left by commits that failed half way, at most weekly (`gc_state`), limited to 20 x
  100 snapshots a run, and a range scan on the primary key.
- `gcBlobs`: `NOT EXISTS (birth row)` plus the manifest test, `RETURNING id, size`. `// QUOTA HOOK: used_bytes -= size`
  marks the place where blob deletion has the per-blob sizes and has just deleted the `blob_owners` rows.

`EXPLAIN QUERY PLAN` (SQLite 3.46 on migrations 0001-0008 + 0011). The old prune query read
`SEARCH n USING COVERING INDEX snapshots_layer (profile_id=? AND layer=?)`, i.e. every snapshot of the layer for every
candidate, and `SCAN h` on `layer_heads`:

```
prune candidates
  SEARCH s USING INDEX snapshots_created (created_at<?)
  SEARCH h USING COVERING INDEX layer_heads_snapshot (snapshot_id=?)
  SEARCH n USING COVERING INDEX snapshots_layer (profile_id=? AND layer=? AND created_at>? AND created_at<?)
fold (per pruned snapshot)
  SEARCH c USING INDEX snapshots_ref_parent (ref_parent=?) ; SEARCH e USING PRIMARY KEY (snapshot_id=?)
  DELETE ... SEARCH snapshot_blobs USING PRIMARY KEY (snapshot_id=?)
blob GC
  SEARCH b USING INDEX blobs_age (created_at<?)
  SEARCH sb USING COVERING INDEX snapshot_blobs_live (blob_id=?)
  SEARCH s USING COVERING INDEX snapshots_manifest (manifest_blob=?)
legacy conversion candidates
  SCAN s USING INDEX snapshots_legacy ; SEARCH p USING INDEX sqlite_autoindex_snapshots_1 (id=?)
orphan refs
  SEARCH sb USING PRIMARY KEY (snapshot_id<?) ; SEARCH s USING COVERING INDEX sqlite_autoindex_snapshots_1 (id=?) LEFT-JOIN
quota sum
  SEARCH p USING INDEX profiles_account (account_id=?) ; SEARCH r USING PRIMARY KEY (profile_id=?)
```

### 33.4 Tests

`agent/internal/cdc`: golden table and cut points, bounds, average size, stream equals buffer, wrong size hint, shift
resistance, buffer reuse; `measure_test.go` is the gated measurement above. `snapshot/chunking_test.go`: chunks cover
the file, index save/load keeps lengths, index-reused refs read back the right bytes, a small edit touches at most
three chunks. Worker `refs.test.ts`: random sequences of commits, rollbacks and prunes (six seeds), then retention
through `pruneSnapshots` and `gcBlobs`, asserting after every step that each kept snapshot's derived set equals what its
client declared, that the birth rows equal the union of those sets, and that GC deletes exactly the unreferenced blobs;
plus a legacy chain (with a branch) converted in partial runs, a pruned base with delta children, the quota refusal and
the orphan sweep. e2e `e2e-chunking.sh`: a 12 MiB file with insert, overwrite, delete and append edits, each pushed and
pulled byte-identical on the second computer; a mid-file insert uploads a handful of blobs; then retention and blob GC
on the server (`wrangler dev --test-scheduled`) and a byte-identical restore of every kept snapshot.

