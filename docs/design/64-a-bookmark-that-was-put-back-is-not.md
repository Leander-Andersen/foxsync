## 64. A bookmark that was put back is not deleted again by an old tombstone

A tombstone deletes a bookmark that only one side of a merge has (and the base lacks) when the deletion is newer
than the bookmark. A tombstone the base already had is excluded: whatever holds the bookmark after that base put it
back on purpose (the edit won a delete-against-change conflict, "use this computer's copy", a restore), although its
own date can be older than the deletion. Before this, the computer that had deleted it carried the tombstone into its
next commit and deleted the kept bookmark later without a trace, or raised a false conflict against the next edit.

