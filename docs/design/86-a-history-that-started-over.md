# 86. A history that started over

When Firefox finds places.sqlite damaged it renames it to `places.sqlite.corrupt` and starts an empty one, without a question.
The bookmarks come back only when it has a backup of its own; the history never does. foxsync took what was missing for deleted
and emptied the history and the bookmarks of all other computers. The same happened when somebody removed the file.

`engine/placesborn.go` sees it: the date of the bookmark root is when the database was made, and it stays for as long as the
database lives. When it is later than the snapshot this computer last synced, the browser began a new one. (One that foxsync
put there is older than the snapshot it came in.) History and bookmarks then count as never received (section 60): both are
merged as in a first transfer, so everything comes back and what was added since is kept. Each database is looked at once
(`placesborn|` in bases.json), so a wrong clock can cause one merge without deletions at most, not lasting ones.

Clearing the history is no new database: that stays a deletion.

## Bookmarks of a profile that still waits for the synced ones

A profile can hold bookmarks of its own while the synced ones could not be written yet. A newer places.sqlite of another
computer replaced the file, and they were gone without having been sent. Every restore now writes both while that waits, and does
not record the result as synced, so the next push sends the profile's own.
