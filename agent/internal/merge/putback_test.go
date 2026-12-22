package merge

import (
	"testing"

	"foxsync/internal/places"
	"foxsync/internal/snapshot"
)

// The head holds a bookmark again although it was deleted before (an edit won the conflict, or "use this computer's
// copy"). The computer that deleted it carries the old tombstone from its base: that must not delete it a second time.
func TestPutBackBookmarkSurvivesOldTombstone(t *testing.T) {
	const g = "bmShop000001"
	gone := &snapshot.Manifest{Bookmarks: &places.Tree{Nodes: map[string]places.Node{}, Tombstones: map[string]int64{g: 2_000_000}}}
	back := &snapshot.Manifest{Bookmarks: &places.Tree{Nodes: map[string]places.Node{g: {Type: places.TypeBookmark, Title: "Shop", Modified: 1_000_000}}}}
	for name, x := range map[string][2]*snapshot.Manifest{"remote has it": {gone, back}, "local has it": {back, gone}} {
		res, err := Merge(gone, x[0], x[1], Options{Now: 10})
		if err != nil {
			t.Fatal(err)
		}
		if b := res.Manifest.Bookmarks; b == nil || b.Nodes[g].Title != "Shop" {
			t.Errorf("%s: the bookmark was deleted again", name)
		}
	}
}
