# 79. Speed: a sync fills the line and the processor

A sync of a 125 MB profile took 20 s on any line: one request per chunk, one thing after another. The goal is a line of
1 Gbit/s that is full, and a small change that costs little more than its round trips.

**Bundles.** `POST /api/blobs/get` (`{"ids": [...]}`, 1-64) streams the blobs in the order asked for;
`POST /api/blobs/put` takes up to 64 (16 MiB in all) and answers `{"results": [{"id", "status"}]}` with `stored`,
`existed` or `refused`. A frame is 32 bytes of id, a 4 byte big-endian length and the bytes; length 0xFFFFFFFF means "not
here". Ownership, quota and the rule that stored bytes are never overwritten are those of the single routes, which stay.
What a bundle refuses, or does not bring, goes through the single route: its answer says why. A server without bundles
(404/405) is remembered for an hour (`api/bundle.go`, `worker/src/bundle.ts`).

**How many at once** (`engine/transfer.go`, `pace`). Eight bundles to begin with; the number doubles while that moves over
15 % more bytes per second (32 at most) and is halved after a failure. From four bundles on, each has a TCP connection of
its own (`Client.Wide`): a shared HTTP/2 connection is one TCP stream. A server on this computer gets four.

**Nothing is fetched that is here.** A changed database is compared with its last synced version: the chunks both share are
read from the staged copy (`writeBase`). The snapshots looked up are remembered for the length of one sync.

**Nothing waits for the disk that can be made again** (`fsutil.WriteFileCache`). The chunk cache, working copies and the
records state.go calls `rebuilt` are written without a flush. A power cut can leave them empty or damaged: the cache is
verified on every read, the records then count as empty. What says what was synced (bases, generations, pins), the backup
and the written `places.sqlite` are flushed as before.

**Several cores** (`snapshot/cores.go`): copying, hashing, opening chunks and compressing the backup, on half of the cores
and eight at most. New files are put together side by side but replaced one by one in the order of their names, so an
apply that fails stops at the same place each time.

**After an apply** the state of the files is kept as the next push's index, so that push reads only what changed since. It
never answers "nothing changed" by itself: the layers are compared.

**Heads** of all layers are asked for together while the profile is being read. An answer is used once and for three
seconds; a head that moved meanwhile is met by the commit, which names its parent.

**A file that is being written** (`snapshot/stage.go`, `settled`). A copy taken between the emptying and the writing of a
file is empty, and would go out as a deletion. A plain file that changed during its copy, or was written within the last
20 ms, is copied again, five times at most; then it waits for the next round like an unreadable file (settings and
bookmarks stop the round instead). A file that became empty within the last 2 s is never taken: its writer may only be
slow. Databases are read in one transaction and need none of this.

**What changed on Windows** (`snapshot/sig_windows.go`). The file index needs a fingerprint that a changed file cannot keep:
volume, file number, size, and both the time of the last write and that of the last change of any kind. Windows may note
these only when the writer closes the file, so a database counts as changed while the browser runs.

**Orphans.** A bundle is written as it arrives, so a broken upload can leave objects no row knows. The GC lists a part of the
bucket on every run and removes blob objects older than a day without a row (`worker/src/gc.ts`). An upload over such an
object looks at it, takes a row (`takeBlob`), which keeps the sweep away, and replaces only the object it looked at
(in this order: else an upload that was overtaken would replace what the other one registered). A row that has
no owner and that no snapshot names is what an interrupted upload left: the next upload takes it over. The `created_at` of a
taken row tells whose it is: only the upload that took it last becomes the owner. What a broken or refused bundle did write
is registered all the same, so that the quota counts it and the GC removes it.

**Measuring:** `FOXSYNC_SPEED=80 go test ./internal/engine -run 'TestSpeed$' -v` (80 ms per request);
`FOXSYNC_SPEED_WHERE=9` adds where the time goes, `FOXSYNC_SPEED_OLD=1` is a server without bundles.

| 125 MB profile, 80 ms per request | before | now |
|---|---|---|
| first upload | 22.6 s | 2.2 s |
| first download | 19.7 s | 3.3 s |
| small change, sending | 20.1 s | 1.8 s |
| small change, receiving | 8.6 s | 2.5 s |
