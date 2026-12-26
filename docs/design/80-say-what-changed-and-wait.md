# 80. An upload says what changed, and what changes by itself is uploaded less often

A browser nobody uses could make a version at every push, all day: an add-on writes its own storage on a timer. Nothing
in foxsync said what an upload held.

## Names

Every committing round names what differs from the version that already held this computer's changes (the base, or the
folded manifest of section 55): file paths, setting names, "bookmarks", an add-on's id ("data of" for its storage),
"look", "conflict list". At most ten, then "and N more". Names only, never values. They are in `daemon.log`
(`changed=`), in the output of `foxsync sync` and `push`, and in `status --changes`.

## Waiting

Only a push of the background sync while the browser runs holds anything back, and only when everything that differs
in a layer is add-on storage or a plain file. History, site permissions, containers, settings (also `user.js` and
per-site settings), bookmarks, the look, an add-on itself and the conflict list never wait.

When exactly the same items were the only differences in the three committing rounds before, they wait until 20 minutes
after their last upload, then 40, then 60 and no longer. These go up at once, with everything that waits:

- any other change, in the same layer or in another layer of the round;
- `foxsync sync` and `push`, a sync asked for in the web app, the sync after the browser closes or at the next start.

The record (`selfchange/` in the data folder) holds the names, the count and the time. Without it there is one upload
too many, never one too few. While something waits the file index of the last push is kept, so unchanged files are
still not read, and the computer does not count as synced: `status` shows the layer's change waiting and when it goes,
`doctor` says so, and the "Synced" time does not move.

Not excluding such data is deliberate: it is the add-on's data, and it may matter.
