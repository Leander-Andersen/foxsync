package merge

import (
	"encoding/json"
	"testing"

	"foxsync/internal/snapshot"
)

// A decision matches the same loser whichever way round Kept points (Kept depends on who merged).
func TestDecidedMarkerIgnoresKept(t *testing.T) {
	dec := snapshot.ConflictEntry{Kind: "pref", Key: "k", Kept: "local", Other: json.RawMessage(`"old"`), At: 5, Rule: "pref", Resolved: 50, ResolvedAction: "keep_other"}
	reopened := snapshot.ConflictEntry{Kind: "pref", Key: "k", Kept: "remote", Other: json.RawMessage(`"old"`), At: 60}
	b := mfst(map[string]any{"k": "new"})
	b.Decided = []snapshot.ConflictEntry{dec}
	l := mfst(map[string]any{"k": "new", "x": "1"})
	l.Decided = []snapshot.ConflictEntry{dec}
	r := mfst(map[string]any{"k": "new"})
	r.Conflicts = []snapshot.ConflictEntry{reopened}
	res := runAt(t, newStore(), b, l, r, Options{})
	if len(res.Manifest.Conflicts) != 0 {
		t.Fatalf("the decided conflict stays open: %+v", res.Manifest.Conflicts)
	}
}

// Entries that differ only in Kept are one entry.
func TestConflictListsDedupeIgnoresKept(t *testing.T) {
	a := snapshot.ConflictEntry{Kind: "pref", Key: "k", Kept: "local", Other: json.RawMessage(`"old"`), At: 1}
	b := a
	b.Kept = "remote"
	out := mergeConflictLists(nil, []snapshot.ConflictEntry{a}, []snapshot.ConflictEntry{b}, nil, 0, 0)
	if len(out) != 1 {
		t.Fatalf("want one entry, got %+v", out)
	}
}

// Parts entries match on the parts of the loser only.
func TestDecidedPartsIgnoreOtherFields(t *testing.T) {
	a := snapshot.ConflictEntry{Kind: "bookmark", Key: "g", Kept: "local", Parts: []string{"title"}, Other: json.RawMessage(`{"title":"T","url":"u1"}`)}
	b := snapshot.ConflictEntry{Kind: "bookmark", Key: "g", Kept: "remote", Parts: []string{"title"}, Other: json.RawMessage(`{"title":"T","url":"u2"}`)}
	if entryKey(a) != entryKey(b) {
		t.Fatalf("keys differ: %q %q", entryKey(a), entryKey(b))
	}
	b.Other = json.RawMessage(`{"title":"X","url":"u1"}`)
	if entryKey(a) == entryKey(b) {
		t.Fatal("different loser parts must differ")
	}
}
