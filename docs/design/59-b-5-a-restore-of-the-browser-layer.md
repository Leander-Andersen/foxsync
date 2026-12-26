## 59. b.5 a restore of the browser layer re-applies the common bookmarks

places.sqlite is a file of the browser's own layer, while the bookmark tree is part of the common layer. A sync that
merges the common layer (and writes the merged bookmarks) and then pulls a newer browser layer replaced places.sqlite
with the copy another computer uploaded earlier: a bookmark merged or resolved since was undone on disk, and the next
push sent the old bookmark back up (a resolved bookmark conflict came back with the losing title). A restore that
writes places.sqlite without the common layer now writes the bookmarks of the common layer this computer is on (its
folded merge, else its base) into it again. If that fails the bookmarks are marked pending, so the next push does not
read the missing ones as deleted. Test: the bookmark rows of TestResolvedConflictMatrixKinds.

