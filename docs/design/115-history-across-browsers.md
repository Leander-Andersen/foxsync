## 115. History between different Chrome-family browsers

A choice per synced profile (page, and `foxsync history <profile> --other-browsers on|off`), off by default. It is made
on any computer and holds for all browsers and computers of that profile from their next sync; it is a setting
`foxsync.history.choice` of the shared, encrypted layer. An older foxsync does not take part. History between
computers with the same browser works as before, on or off.

### What is added

With the browser closed, after a sync, the `History` of every other browser of the synced profile (its own layer on the
server) is read, and pages and visits only go into this profile's own `History`: visits opened as a page of their own
(no frames, reloads or middle steps of a redirect), with a web address, at most 90 days old. The visit count, typed
count and last visit of the page follow. Downloads, search terms and every vendor table or column stay untouched. A
copy of the file is changed in one transaction, checked, and put in place only if nothing touched the original
meanwhile. Only database version 70 on both sides; otherwise the browser is left out and the page says so.

Off again: what was added stays, nothing new comes. On again: the last 90 days are looked at, without what was deleted.

### Deleted visits are not passed on

Each computer keeps, per linked profile, a record of the visits its `History` has had. A recorded visit that is younger
than 80 days (the browsers forget at 90) and no longer in the file was deleted: it gets a mark. The marks are part of
the shared layer, one setting per day (`foxsync.history.gone.<day>`), merged as a union, and every computer keeps its
own copy of all it has seen, pruned after 90 days. No visit with a mark is added to any browser. Marks are made and
sent whether or not the choice is on, so that nothing deleted earlier appears when it is switched on. Browsers that
already have the visit keep it: a mark never deletes anything.

A mark is the first 8 bytes of SHA-256 over the address and the visit's time to the microsecond; beside it only the day.
The server sees nothing of it. Who can open the layer learns how many visits of which day were deleted; to test whether
a certain address was among them they would need that visit's time to the microsecond.

A `History` file made new, restored from an old backup or damaged gives many marks. Less is shared then; nothing is
lost, and there is no way to take marks back.

Bound: 100,000 marks. Over it the oldest days are dropped and a floor (`foxsync.history.floor`) says that no visit
older than them is added anywhere. Measured with 100,000 visits: recording them takes 0.33 s at each sync, 100,000
marks are about 1.1 MB in the shared layer (hashes do not compress), which is sent with each change of that layer.

### Backups

Adding history takes no full backup. The `History` as it was before the last addition is kept, compressed, as one file
per linked profile (`backups/history-before-…`), outside the rotation of the full backups.

### Limits

- A visit is only known to be gone when foxsync had read it before: one made and deleted between two reads is never
  recorded, and never sent either.
- A deletion reaches the others with this computer's next sync; until then another computer can still add the visit.
- An older foxsync that sends the shared layer drops the choice and the marks; the next send of a newer one puts them
  back.
- Between computers with the same browser everything is as before this section: their `History` files are synced as
  files, and where both sides changed, the union of both can bring a deleted visit back to that browser. Such a
  computer receives added visits like any other history of that browser; with the choice made per synced profile, it
  has the same choice.

### Measured

The merge itself: Chromium 156, Chrome 159, Edge 159, Brave 1.101, Vivaldi 8.3, Opera and Opera GX 142, all 42 pairs,
the visit added and still there after a start; on the history page in all but Vivaldi, whose page cannot be read by a
script.
