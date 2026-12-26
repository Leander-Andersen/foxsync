## 55. 0.11.0 resolved conflicts stay resolved (folded base)

### 55.1 Symptom

Resolving a conflict ("Keep current" or "Use other side") and even "Restart the browser now" did not make it go away: the same
conflict was listed again after the next sync. Seen on Linux, with the browser open on the computer that held the losing value.

### 55.2 Cause

A computer whose browser is open merges (`pushLayer`, 409, `ThreeWay.Resolve`) and commits the merge, but does not write the
merged state to the disk, and its base deliberately stays at the old snapshot (section 4: the base advances only once the merged
state is on disk). Every later round stages the same unchanged files, compares them with that old base, sees "changed", gets 409
and merges again. The only thing that stopped the old losing value from being recorded again was `lostBefore` and the repeat
check of `conflictParts`, which read the REMOTE HEAD's conflict list. Resolving removed the entry from that list, so the next round
decided the stale value again and recorded the conflict again. "Restart the browser" hit the same trap: after the browser closed,
the first push still merged against the old base before the head was applied. Other computers whose browser was open did the same
after any resolve.

### 55.3 Fix 1: the folded base (the main fix)

After a successful `ThreeWay.Resolve` (a commit and the case where the head already had everything), the device stores the local
manifest L it just merged, per mapping and layer, in `<data>/folded/<hash(mapping)>-<layer>.json` (`state.Folded`): L sealed with the
profile key exactly like a cached blob (`Keys.SealBlob`), plus the snapshot it was folded into and the real base it was made
against. The base, the layer and the profile id are also sealed inside the payload and checked when it is opened, so a record file that was copied from another base, layer or profile is ignored. It is not the blob cache (that is pruned by age) and the server is not asked to keep L (unreferenced blobs are collected).
While the record exists and the real base is still the one it was made against, `pushLayer` uses L instead of the base manifest:
- as the comparison base (`sameAsBase`): local equal to L is "no change", so with a newer head the layer is `behind` and the head is
  applied once the browser is closed (the fingerprint of the old base is not used then: a local state equal to the old base is a change since the fold);
- as the merge base (`Conflict.BaseM`): values the owner did not touch since L take the remote side, no conflict; values changed since L
  are real changes against L.
`Conflict.Base`, the commit's `base` and `merge_parent` stay the real old snapshot id (the server only format-checks the latter).
The record is cleared in `State.SetBase` (so after every push, restore, adoption, make-current and the lost-base recovery) and whenever the
mapping is removed (unlink, delete of the profile, a deleted-on-server notice, a failed variant). Reading never deletes: a record made against another base, or one that cannot be read or opened, is only ignored (old behaviour, one log line), because `status --changes` reads it without the profile lock. A merge against a lost base (the stored base snapshot was removed by retention) is folded too, against the base id the device still stores, so a computer with an open browser does not redo the keep-both merge every round. "Use this computer's copy" (make current) takes the conflict lists from the head it commits over, not from the older base.

A computer that never synced the layer records L too, as made against "none". This is for a first transfer (merge) whose
merged state could not be written (DESIGN section 75): the retry merges with L as its base, so what was saved since is a
change on top of L. The merged head is never that base: everything it has from the other computers would read as deleted
here.

What L means per use (`baseM` of `pushLayer`):
| Use | Base used | Why |
|---|---|---|
| `sameAsBase`, merge (`Resolve`) | L | the point of the fix |
| `merge.Carry` (tombstones, conflict list) | L | L holds the tombstones with their original dates; a bookmark missing from L is a deletion since L; the conflict list L carries equals the old base's |
| `CarryDeferred`, `CarryUnstorable` | L | a file the browser holds locked keeps the entry L had, which is what the disk still holds |
| `withLook`, `Stabilise`, `changeTimes`, `BookmarksPending` | L | all describe "what is unchanged since the last time this computer looked"; L is that moment, and its `changed_at` keeps the dates of values changed before the fold |
| `merge_parent`, commit `base`, `stamp` parent | the real base | server contract; generations come from L (never lower than the base's) |

### 55.4 Fix 2: resolved entries remain as decided markers (safety net)

`ResolveConflicts` moves a resolved entry from the manifest's `conflicts` list to a separate list `decided` (`resolved` unix seconds,
`resolved_action`, `resolved_by` device id on the entry) and no list or count reads it (`Conflicts`, the status/tray count, `inspect`, the
CLI `foxsync conflicts`). `lostBefore` and the repeat check of `conflictParts` read both lists of the remote head, so the stale losing
value is still recognised, from any computer. For "Use other side" the value that was in use is now the loser: for prefs, look, bookmarks and
files the entry's `Other` becomes that previous value (`kept` flips, `kept_at` and `other_at` swap); for the other kinds the original entry stays as the marker.
An entry that records only some parts (`parts`: a bookmark's title, a look's icon) is compared on those parts only, in both checks, because the stored
previous value is the merged one and carries the other side's untouched parts, which a stale computer's whole value never equals.
`Carry` and the three-way merge unite the decided lists of base, remote and local by kind/key/kept/other; an entry that is decided on either side is
removed from the open list. Decided entries never expire by age (pass 1 of the b.5 review: a computer offline for months must not bring a decided conflict back); only their own cap
(`maxDecided` 5000, oldest decisions first) bounds them, and they never push an open entry out of the open cap. Only the open entries keep a file loser's chunks alive (`Blobs()`); a decided entry needs the loser's identity, not its content, and never pins chunks (review pass 2: decisions do not expire, so pinning would keep every loser forever, and a chunk the server dropped would make every later commit fail with `blob_not_owned`). A commit over the head (use local, make current) builds its blob list after the head's lists are put in, and drops an open file entry whose content the server no longer has. A decided entry found in the open list (an early test build wrote them there) is moved to `decided` when the manifest is read.

### 55.5 Compatibility

No server change. Agents before this change (0.10.x, 0.11.0-b.2/b.3) decode the manifest without the `decided` field and write the `conflicts`
list back on any push, even a fast-forward (`merge.Carry`). That is why the decisions are in a field of their own and not in `conflicts`: an old
agent drops the field and nothing becomes open again. What is lost is only the safety net (the decided markers) until a newer agent merges again;
the folded base (Fix 1) does not depend on other computers. Not covered: a computer that merges after another one used "Make current" (section 43)
while its browser is open still merges against its old base until its own first folded record exists (it makes one on that first merge).

### 55.6 Tests

Go: `engine/stick_test.go` (two computers, one browser open: keep current and use other side, with and without the folded base, the head has
no open conflict and the resolved value, the disk takes it after the close; the same computer resolving and restarting),
`engine/review4_test.go` (the head as an old agent decodes it has no entry in `conflicts`; a lost base with the browser open is folded and not redone;
a pref changed and a bookmark deleted after the fold are pushed; `SetBase` clears the record; reading never deletes; the record is bound to base,
layer and profile; removing a mapping forgets its records; make-current keeps resolved entries resolved),
`merge/decided_test.go` (stale loser recognised, never resurrected as open, expiry, own cap, `Carry`, old-struct round trip, partial bookmark loser compared on its parts).
They fail without the fix. e2e: `e2e-merge2` section 10 through the CLI with a fake lock.


### 55.7 A later deletion is a new question

An entry whose loser is a deletion stores `null`, so all of them for one key looked alike: after the owner kept the value
once, a later deletion of the same setting, file, bookmark, add-on or add-on file that lost to an edit was taken for the
answered one and dropped without an entry.

A decided `null` entry now covers a deletion only when that deletion can have been made before the answer:
- the other side (the head) lacks the value: the head has the answer, so it was deleted since. Always new;
- this computer deleted it: new when its base has seen the answer, which is `base.gen >= resolved_gen` (the generation of
  the snapshot that carries the decision, set by the resolve). Entries answered by older versions have none; then
  `base.created_at > resolved`.
A new one is recorded with `nth` (0, 1, 2 ...), which is part of its identity (`EntryKey`), so the decided list does not
drop it. An entry that is still open for the key stands for every further deletion: one question at a time.
Older agents ignore both fields and may drop them on a push; to them all deletions of a key are one, as before.
Tests: `engine/redelete_test.go`, `merge/redelete_test.go`.
