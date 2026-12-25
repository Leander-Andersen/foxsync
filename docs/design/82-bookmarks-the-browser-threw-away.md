# 82. Bookmarks the browser threw away

Up to 0.12.0-b.2 a synced bookmark could disappear on every computer although nobody deleted it.

Firefox and Waterfox keep in `moz_places.foreign_count` how many bookmarks and keywords point at a page. The triggers that
do it are temporary: they exist only inside a running browser. foxsync wrote bookmarks into the file and left the count at
0. Every few minutes the browser removes pages with count 0 and no visit, and the bookmark goes with them. The next push read
that as a deletion and sent it to everyone. It hit bookmarks that had to be inserted here (Firefox and Waterfox copies of one
profile, or both computers had browsed) and whose page was never opened on that computer. The unit tests did not see it
because their made-up database had such a trigger stored in the file.

- `places.Apply` and `places.MergeHistory` end with the recount of Firefox's own maintenance (`places/refcount.go`).
- Every sync with the browser closed looks for pages counted too low and corrects them (`places.RepairCounts`), so
  bookmarks that an earlier version wrote are safe from then on. A healthy file is only read.
- What is lost already does not come back by itself: a tombstone does not say who caused it.
- `e2e-bookmarkexpiry` runs the browser's own removal in a real Firefox.

## An apply that stops half-way

places.sqlite was replaced first and the bookmarks were written into it at the end. When something failed in between (full
disk, a file held by another program, the power), the next push read a file without the newest bookmarks as deletions. Now
the bookmarks go into the new file before it takes the old one's place, also in a restore of only the browser's own layer
(they come from the common layer this computer is on). When they cannot be written (unknown schema), the profile is marked as
waiting for its bookmarks before the file is replaced.
