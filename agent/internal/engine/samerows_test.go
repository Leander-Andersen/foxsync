package engine

import (
	"testing"

	"foxsync/internal/state"
)

// M2: the comparison prepares its manifest as a push does. Bookmarks that were never written into this profile are not
// a change made here.
func TestStatusChangesIgnoresBookmarksThatWereNeverApplied(t *testing.T) {
	w := newFzWorld(t)
	b := w.d[0]
	w.write(b, fzItemNamed("bookmark-all"), "w9")
	changed := func() bool {
		ps, err := b.e.StatusProfile(w.ctx, b.m, true)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range ps.Layers {
			if l.Layer == "common" {
				return *l.Changed
			}
		}
		t.Fatal("no common layer")
		return false
	}
	if !changed() {
		t.Fatal("the bookmark was not seen")
	}
	b.m.BookmarksPending = true
	if err := b.e.updateCfg(func(c *state.Config) error { c.SetMapping(b.m); return nil }); err != nil {
		t.Fatal(err)
	}
	if changed() {
		t.Fatal("bookmarks that are not this profile's count as a change")
	}
}
