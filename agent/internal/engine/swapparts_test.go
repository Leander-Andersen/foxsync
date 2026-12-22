package engine

import (
	"encoding/json"
	"testing"

	"foxsync/internal/places"
	"foxsync/internal/snapshot"
)

// Swapping puts back only the parts both sides changed: the rest of the merged value stays.
func TestSwapPutsBackOnlyTheConflictingParts(t *testing.T) {
	t.Parallel()
	mk := func() *snapshot.Manifest {
		return &snapshot.Manifest{
			Bookmarks: &places.Tree{Nodes: map[string]places.Node{"bm__________": {Parent: "toolbar_____", Type: places.TypeBookmark, Title: "R", URL: "https://merged-from-l.example/"}}},
			Look:      &snapshot.Look{Avatar: "a2", ThemeID: "t2"},
		}
	}
	man := mk()
	other, _ := json.Marshal(places.Node{Parent: "toolbar_____", Type: places.TypeBookmark, Title: "L", URL: "https://l-own.example/"})
	if err := swapIn(man, snapshot.ConflictEntry{Kind: "bookmark", Key: "bm__________", Other: other, Parts: []string{"title"}}); err != nil {
		t.Fatal(err)
	}
	if n := man.Bookmarks.Nodes["bm__________"]; n.Title != "L" || n.URL != "https://merged-from-l.example/" {
		t.Fatalf("swap reverted more than the title: %+v", n)
	}
	lo, _ := json.Marshal(snapshot.Look{Avatar: "a1", ThemeID: "t1"})
	if err := swapIn(man, snapshot.ConflictEntry{Kind: "look", Key: "look", Other: lo, Parts: []string{"theme"}}); err != nil {
		t.Fatal(err)
	}
	if man.Look.ThemeID != "t1" || man.Look.Avatar != "a2" {
		t.Fatalf("swap reverted the icon too: %+v", man.Look)
	}
	// an entry of an older agent has no parts: the whole value comes back
	man = mk()
	if err := swapIn(man, snapshot.ConflictEntry{Kind: "look", Key: "look", Other: lo}); err != nil || man.Look.Avatar != "a1" {
		t.Fatalf("whole swap: %v %+v", err, man.Look)
	}
	// a swapped value is dated as the newest change
	stampSwapped(man, snapshot.ConflictEntry{Kind: "pref", Key: "p"})
	stampSwapped(man, snapshot.ConflictEntry{Kind: "look", Key: "look"})
	if man.ChangedAt["pref:p"] == 0 || man.ChangedAt["look"] == 0 {
		t.Fatalf("swapped values not dated: %v", man.ChangedAt)
	}
}

// What another computer merged is judged by this computer's own rules.
func TestEntryAutoFollowsThisComputersRules(t *testing.T) {
	t.Parallel()
	c := snapshot.ConflictEntry{Kind: "pref", Key: "k", Rule: "pref", Auto: true}
	if !entryAuto(c, nil) {
		t.Fatal("default: auto")
	}
	if entryAuto(c, map[string]string{"pref": "ask"}) {
		t.Fatal("this computer asks for prefs: the entry needs the owner whatever the merging computer decided")
	}
	if entryAuto(snapshot.ConflictEntry{Kind: "pref", Key: "k"}, nil) {
		t.Fatal("an entry of an older agent needs the owner")
	}
}
