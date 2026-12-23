## 73. Site permissions are merged row by row

`permissions.sqlite` changed on every computer without anybody doing anything: add-ons' rows carry this profile's add-on
id (`moz-extension://<uuid>`), there are permissions that end with the session or at a time, and a table of last visits.

- Those rows and visit times are neither compared nor synced: the staged copy loses them, and applying a snapshot keeps
  this computer's own (`places.StripOwnPerms`, `places.KeepOwnPerms`). What cannot be kept is warned about.
- When the other rows say what the base says, the base's file is staged, so dates and visits make no commit. Push, status and the fingerprint taken after an apply build their manifest with one function (`buildOnBase`): a step that only the push had made every computer upload in turn.
- Firefox turns a permanent permission into the timed one given over it. A timed row over a permission the base holds
  therefore means "unchanged", never removed; and it is not put back over a permanent row that arrives, so that an allow
  for a while cannot undo a block.
  That holds only while the timed row is there. When the time ends Firefox removes it, foxsync reads that as removed,
  and the permanent permission under it (a block, say) is then removed on the other computers too.
- The other rows are compared and merged by origin and type, the origin whole (with `^userContextId=N`). Different sites
  combine. Only the same permission changed differently on both is a conflict: the newest `modificationTime` wins, each
  held to the moment its change can have been made (section 50.4). Without a base, or on a tie, a block wins. A changed
  permission beats a removed one.
- The entry is resolved by itself (rule "Other files", section 50). "Use other side" changes only the site permissions
  the entry names.
- A file that has no site permission at all where the base had more than three is taken for damaged (Firefox replaces a
  damaged one by an empty one): the base's are kept, with a note. So removing more than three permissions by clearing all
  of them does not travel.
- A schema other than 12 or 13 is handled as any database, as before.

`content-prefs.sqlite` (per-site zoom and the like) is still merged as a whole file; it has the same weakness.
b.7 loses its own add-on pages' camera or microphone permission when it applies a snapshot without those rows.
