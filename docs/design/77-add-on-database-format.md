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
- **Comparing** (`merge/samedb.go`, `engine/samerows.go`) uses the older form on both sides: the same data in either
  format is no change and no conflict. A large value's file takes the base's entry only together with its database.

**A form foxsync does not know** (layout above 27, value version above 9, or a value of a layout 27 database that
cannot be read) is synced as it is. It is written only into a profile whose browser can read it: one of its own
databases already has that layout and value version, or, for layout 27, it last ran as Gecko 161 or later. Otherwise
the database stays as it is, counts as not received (section 60), is not sent over the newer one, and one warning names
the add-on. Which Gecko version a future format needs cannot be known in advance, so there the databases of the profile
are the only evidence.

A database with a value without the known header is not translated at all.
