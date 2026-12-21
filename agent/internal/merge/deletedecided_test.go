package merge

import (
	"encoding/json"
	"testing"

	"foxsync/internal/snapshot"
)

func decidedOf(kind, key string, loser any) snapshot.ConflictEntry {
	b, _ := json.Marshal(loser)
	return snapshot.ConflictEntry{Kind: kind, Key: key, Kept: "remote", Other: b, At: 5, Resolved: 50, ResolvedAction: "keep_other", ResolvedBy: "DESKTOP"}
}

// Delete versus change: the owner decided the deletion over the changed value ("Use other side"). A computer that still
// holds the changed value and merges again (its folded state is gone) must not bring it back or re-open the conflict.
func TestDecidedDeletionStandsAgainstTheStaleChangedValue(t *testing.T) {
	t.Run("pref", func(t *testing.T) {
		b := mfst(map[string]any{"k": "orig", "o": "1"})
		l := mfst(map[string]any{"k": "changed", "o": "1"})
		r := mfst(map[string]any{"o": "1"})
		r.Decided = []snapshot.ConflictEntry{decidedOf("pref", "k", "changed")}
		res := runAt(t, newStore(), b, l, r, Options{})
		if _, ok := res.Manifest.Prefs["k"]; ok || len(res.New) != 0 || len(res.Manifest.Conflicts) != 0 {
			t.Fatalf("deletion undone: %v new=%+v open=%+v", res.Manifest.Prefs, res.New, res.Manifest.Conflicts)
		}
	})
	t.Run("pref mirror", func(t *testing.T) {
		b := mfst(map[string]any{"k": "orig", "o": "1"})
		l := mfst(map[string]any{"o": "1"})
		r := mfst(map[string]any{"k": "changed", "o": "1"})
		r.Decided = []snapshot.ConflictEntry{decidedOf("pref", "k", "changed")}
		res := runAt(t, newStore(), b, l, r, Options{})
		if _, ok := res.Manifest.Prefs["k"]; ok || len(res.New) != 0 {
			t.Fatalf("deletion undone: %v new=%+v", res.Manifest.Prefs, res.New)
		}
	})
	t.Run("pref not decided still keeps the changed value", func(t *testing.T) {
		b := mfst(map[string]any{"k": "orig"})
		l := mfst(map[string]any{"k": "changed"})
		r := mfst(nil)
		res := runAt(t, newStore(), b, l, r, Options{})
		if res.Manifest.Prefs["k"] != "changed" || len(res.New) != 1 {
			t.Fatalf("a deletion must not beat a modification: %v %+v", res.Manifest.Prefs, res.New)
		}
	})
	t.Run("file", func(t *testing.T) {
		s := newStore()
		bf, lf := s.file("orig", 1), s.file("changed", 9)
		b := &snapshot.Manifest{V: 1, Layer: "common", Files: map[string]snapshot.FileEntry{"user.js": bf}}
		l := &snapshot.Manifest{V: 1, Layer: "common", Files: map[string]snapshot.FileEntry{"user.js": lf}}
		r := &snapshot.Manifest{V: 1, Layer: "common", Files: map[string]snapshot.FileEntry{}}
		r.Decided = []snapshot.ConflictEntry{decidedOf("file", "user.js", lf)}
		res := runAt(t, s, b, l, r, Options{})
		if _, ok := res.Manifest.Files["user.js"]; ok || len(res.New) != 0 {
			t.Fatalf("deletion undone: %v new=%+v", res.Manifest.Files, res.New)
		}
	})
	t.Run("bookmark", func(t *testing.T) {
		b := &snapshot.Manifest{V: 1, Layer: "common", Bookmarks: baseTree()}
		b.Bookmarks.Nodes["bm__________"] = bm("bm__________", "toolbar_____", 0, "orig", 5)
		l := &snapshot.Manifest{V: 1, Layer: "common", Bookmarks: cloneTree(b.Bookmarks)}
		r := &snapshot.Manifest{V: 1, Layer: "common", Bookmarks: cloneTree(b.Bookmarks)}
		n := bm("bm__________", "toolbar_____", 0, "changed", 50_000_000)
		l.Bookmarks.Nodes["bm__________"] = n
		delete(r.Bookmarks.Nodes, "bm__________")
		r.Decided = []snapshot.ConflictEntry{decidedOf("bookmark", "bm__________", n)}
		res := runAt(t, newStore(), b, l, r, Options{})
		if _, ok := res.Manifest.Bookmarks.Nodes["bm__________"]; ok || len(res.New) != 0 {
			t.Fatalf("deletion undone: new=%+v", res.New)
		}
	})
	t.Run("extension", func(t *testing.T) {
		rec := func(v string) *snapshot.ExtRecord {
			return &snapshot.ExtRecord{Entry: map[string]json.RawMessage{"version": json.RawMessage(`"` + v + `"`)}}
		}
		b := &snapshot.Manifest{V: 1, Layer: "common", Extensions: map[string]*snapshot.ExtRecord{"a@x": rec("1")}}
		l := &snapshot.Manifest{V: 1, Layer: "common", Extensions: map[string]*snapshot.ExtRecord{"a@x": rec("2")}}
		r := &snapshot.Manifest{V: 1, Layer: "common", Extensions: map[string]*snapshot.ExtRecord{}}
		r.Decided = []snapshot.ConflictEntry{decidedOf("extension", "a@x", rec("2"))}
		res := runAt(t, newStore(), b, l, r, Options{})
		if _, ok := res.Manifest.Extensions["a@x"]; ok || len(res.New) != 0 {
			t.Fatalf("deletion undone: new=%+v", res.New)
		}
	})
}

// A bookmark's identity (parent, type, title, url) decides whether it is the decided loser: a moved position or a new
// date does not make it another bookmark. A decision stored before with the whole node still matches.
func TestDecidedBookmarkLoserIgnoresPositionAndDates(t *testing.T) {
	old := bm("bm__________", "toolbar_____", 0, "changed", 50_000_000)
	dec := decidedOf("bookmark", "bm__________", old) // stored with the full node, as older agents did
	moved := old
	moved.Index, moved.Modified, moved.Added = 3, 99_000_000, 7
	if !sameLoser(dec, moved) {
		t.Fatal("a moved bookmark is not recognised as the decided loser")
	}
	other := old
	other.Title = "another title"
	if sameLoser(dec, other) {
		t.Fatal("a renamed bookmark must not match")
	}
	open := dec
	open.Resolved, open.ResolvedAction = 0, ""
	openMoved := decidedOf("bookmark", "bm__________", moved)
	openMoved.Resolved = 0
	if got := DropDecided([]snapshot.ConflictEntry{openMoved}, []snapshot.ConflictEntry{dec}); len(got) != 0 {
		t.Fatalf("the moved twin stays open: %+v", got)
	}
	if got := DropDecided([]snapshot.ConflictEntry{open, openMoved}, nil); len(got) != 1 {
		t.Fatalf("twins differing only in position are not deduped: %d", len(got))
	}
	// an entry with parts keeps comparing those parts only
	p := dec
	p.Parts = []string{"title"}
	if sameLoser(p, other) || !sameLoser(p, moved) {
		t.Fatal("a parts entry compares those parts only")
	}
}
