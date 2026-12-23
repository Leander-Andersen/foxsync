# 77. Add-on databases sync in the older IndexedDB format

Firefox 161 raised the IndexedDB layout from 26 to 27 (`PRAGMA user_version` 416 to 432). Older browsers (Firefox ESR
153 to 160, Waterfox) do not open such a database: the add-on is dead. The tables are the same. The only difference is
the header of each stored value, which now names the structured clone version (9) where it had zeros. Newer browsers
read both.

So foxsync always passes on the older form (`snapshot/idbformat.go`): the version bits set to 0 and the layout to 26.
Nothing else in a value changes. A large value is a snappy framed file in `<database>.files/`, named by `file_ids`; only
its first chunk is rewritten. Firefox's chunk checksums leave out the final inversion of CRC32C; the rewritten chunk keeps
the kind it had. Blobs are never touched.

- **Staging** translates foxsync's own copy, never the profile. A newer Firefox that opens a synced database sets the
  layout back to 27; the staged form is still the same, so that is no change.
- **Apply** translates what it is about to write, since snapshots made before hold the newer form. A database and its
  files are written together.
- **Repair on the disk** (`snapshot/idbdisk.go`): agents up to 0.11.0-b.7 wrote the newer form into the profiles of older
  browsers. Comparing sees no difference there, so no apply would ever replace it. Each sync with the browser closed
  therefore translates an add-on's layout 27 database in place, if the browser's own databases
  (`storage/permanent/chrome`) are all of layout 26 and there is at least one. The work is done on copies; the large
  values go into place first and the database last, so a run that was cut off is taken up again. A browser that started
  meanwhile keeps its files (an updated one can open the database although its own are still of layout 26), and the
  repaired files keep their old times, so a repair never counts as the newest change.
- **Comparing** (`merge/samedb.go`, `engine/samerows.go`) uses the older form on both sides: the same data in either
  format is no change and no conflict, and no upload is made only because of the form. A snapshot can still hold the
  newer form (an older agent made it). The next push that happens anyway sends this computer's copy in the older form
  instead of keeping that entry, so agents that do not translate can read it again, and comparing stops costing a
  translation every round. Large value files are compared piece by piece.

A database of layout 27 with a damaged page cannot be read in full, so it counts as one that cannot be translated: it is
left out of the snapshot with a warning, and where an older agent uploaded it, it replaces nothing.

Every value that is understood is translated; one that is not (damaged, no header) stays as it is, and the browser fails
on that value alone. Only the header differs, with one exception: for `ImageData` the body differs too (Firefox 162
writes 88 bytes where older ones expect 80), so an older browser cannot read such a value, nor `getAll` a store that
holds one. A database that cannot be translated because of an error is left out of that snapshot with a warning (the
base's copy is carried) and the rest of the profile syncs.

## Held databases

**A newer form** (layout above 27 or value version above 9) is synced as it is. It is written only into a profile whose
browser can read it: one of its own databases already has that layout and value version. A database of its own in
a later layout than foxsync knows proves the version too: that browser is later than every writer of an earlier layout. Which Gecko version a future
format needs cannot be known in advance, so the databases of the profile are the only evidence. After an update this can
take until the browser has written a value in the new form; until then the database stays held.

While a database is **held** (`engine/idbhold.go`), its storage unit counts as not staged:

- A push carries the base's entries, whatever the disk holds, so nothing is sent over the synced data, not even the
  first defaults of a fresh add-on after a join. This is asked before a merge, not only when writing.
- A round without a change does nothing at all: no merge, apply, backup or warning. One warning is given when the hold
  starts.
- What is remembered (beside what was not received): the format, the held database's chunks, and the unit as this
  computer last really had it.
- It is released when the synced database changes to a readable one, or the browser can read it, and the profile is
  closed. The synced version is written. What was saved here meanwhile becomes one listed conflict, with the synced data
  in use and the local copy as the other side; if the local database did not change, there is no conflict.
- "Use this computer's copy" (section 43) ends the hold: it is about what is on this computer.

A folder `.foxsync-tmp-*` left in a profile by a restore that was cut off is removed by the next sync.

The repair looks for a browser before each database and before it takes a log away, not only before the renames: with two
databases, a browser that started during the first already saves into the log of the second.
