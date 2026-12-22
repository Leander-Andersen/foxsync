## 70. Add-on databases and their blob files; add-ons' dynamic blocking rules

### A database that does not fit its blob files

An add-on's `idb/N.sqlite` lists the files of `idb/N.files/` in its table `file`. Versions up to 0.11.0-b.6 could take the
two from different computers. Reproduced with a real Firefox: a file the database does not list makes the next write fail
with `UnknownError` (Firefox then removes that one file, so each leftover costs one failed write); a listed file that is
not there makes reading the record fail for good.

- **Repair** (`snapshot.RepairAddonData`, at the start of a sync with the browser closed): files the database does not
  list are moved to `backups/strays/<profile>/<time>/` (mode 0600, never uploaded, never deleted). `journals/` stays.
- **A missing file** is put back only from one of this computer's own restore backups, and only when the backup's database
  is the same row for row, its own folder fits it, the record using the file is stored in the database itself (not wholly
  in the file: then the rows say nothing about its content), and all such backups agree on the bytes. Otherwise it stays
  missing and `foxsync doctor` (`profiles.addon_data`) says so.
- **Upload**: files the database does not list are left out. A database with a listed file that cannot be staged is left
  out together with its files; the snapshot keeps the previous version of that unit (nothing, when there is none).
- **Apply** of an older snapshot that holds a mix: unlisted files are not written. A database with a lost file is not
  written over a local one that fits; a local broken one that the snapshot does not have at all is left alone.
- Only Firefox schema versions 25 and 26 are judged. Any other version: nothing is done.
- A computer whose database stays broken does not upload it, so a newer version from another computer replaces it
  (what was there is in the restore backup).

### Dynamic blocking rules

Firefox keeps them in `extension-dnr/<uuid>.json.lz4`, named by the add-on's UUID of the profile. Up to 0.11.0-b.6 that
file travelled as it was: a computer that joined lost its own (not in the snapshot, so deleted) and got files under other
computers' names, which Firefox never reads. b.7 stopped syncing them, so the synced profile's rules never arrived.

- A snapshot now names the file `extension-dnr/<add-on id>.json.lz4`; apply writes it under the local UUID. b.7 ignores
  such an entry and carries it on, as it does every `extension-dnr/` entry.
- After writing one, `InvalidateCaches=1` goes into `compatibility.ini` (what "Clear startup cache" does): Firefox
  otherwise remembers that the add-on has no rules and does not read the file.
- Like other add-on data: joining takes the synced profile's rules (this computer's are in the restore backup), rules made
  later sync, and when two computers changed them the newest file wins (a listed conflict keeps the other).
- A computer that has rules for an add-on of which the synced profile has none keeps them and uploads them.
