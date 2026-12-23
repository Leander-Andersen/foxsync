## 76. "Use the other side" swaps a whole storage unit

A merge decides an add-on's storage unit (section 63) as a whole, but it listed only the files that differed and that the
loser had. Swapping those brought the other database back and left the winner's extra blob files beside it. Firefox
numbers blobs from the database, so the next save tried to create a file that already existed: `UnknownError`, on every
computer, because the stray file synced on.

- One conflict entry per unit and merge (the database's when there is one) now carries `unit`: the loser's whole unit,
  by storage path. Its chunks are kept alive like those of the entry's own loser.
- A pick on any entry of a unit applies to all entries the same merge recorded for it, and `keep_other` replaces the
  unit with exactly the recorded files (the latest merge's, when several are decided at once).
- `foxsync conflicts resolve` leaves an entry whose value in use is no longer the one it showed. For a unit that
  counts for all its entries: when one of them changed, none is swapped, and each is reported as changed meanwhile.
- Entries written by agents up to 0.11.0-b.7 have no `unit` (`engine/oldunits.go`), and one that re-writes the list
  drops it. Such an entry names only the files that differed at the time. Which blob files the other side needs is then
  read from its database: with all of them there (recorded, or still in use), the unit is swapped as a whole; with one
  missing, the entry cannot be swapped, the list says why, and "keep current" clears it. Swapping it file by file left a
  database without its blob, and the add-on could neither read nor save (found by the soak test).
- Stray files that are already in a profile stay: foxsync does not judge stored data. Firefox removes the one in its
  way when the save fails.

The same rule holds for a push while the browser runs: when a unit's database is locked and therefore taken from the
base, its other files are taken from the base too (left out when the base has none). Before, the old database was
committed beside the blob files of the moment.

An agent from before this section drops `unit` when it carries an entry. It is not put back from another copy of the
entry: the server may have removed those files meanwhile, and a commit that names a missing file is refused (422) every
time. "Use the other side" then still swaps every listed file, but may leave one that only the replaced side had.

A blob that no entry names counts as the other side's only when it was stored before the merge: an add-on that makes its
database anew counts its blobs from 1 again. An entry for a blob alone (its database was decided by itself) and one of a
database whose form is not known and that has blobs cannot be used either.
