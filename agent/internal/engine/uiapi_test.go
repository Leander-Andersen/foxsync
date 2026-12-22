package engine

import (
	"encoding/json"
	"testing"

	"foxsync/internal/places"
	"foxsync/internal/snapshot"
)

func TestSwapInPrefFileBookmark(t *testing.T) {
	t.Parallel()
	man := &snapshot.Manifest{
		Prefs:     map[string]any{"a": "kept", "gone": "x"},
		Files:     map[string]snapshot.FileEntry{"user.js": {Size: 1, Chunks: []string{"c1"}}},
		Bookmarks: &places.Tree{Nodes: map[string]places.Node{"g1": {Title: "mine", URL: "https://a"}}},
	}
	other := func(v any) json.RawMessage { b, _ := json.Marshal(v); return b }
	if err := swapIn(man, snapshot.ConflictEntry{Kind: "pref", Key: "a", Other: other("other")}); err != nil || man.Prefs["a"] != "other" {
		t.Fatalf("pref swap: %v %v", err, man.Prefs)
	}
	if err := swapIn(man, snapshot.ConflictEntry{Kind: "pref", Key: "gone", Other: json.RawMessage("null")}); err != nil {
		t.Fatal(err)
	}
	if _, ok := man.Prefs["gone"]; ok {
		t.Fatal("null other must delete the pref")
	}
	fe := snapshot.FileEntry{Size: 9, Chunks: []string{"c2"}}
	if err := swapIn(man, snapshot.ConflictEntry{Kind: "file", Key: "user.js", Other: other(fe)}); err != nil || man.Files["user.js"].Chunks[0] != "c2" {
		t.Fatalf("file swap: %v", err)
	}
	if err := swapIn(man, snapshot.ConflictEntry{Kind: "bookmark", Key: "g1", Other: other(places.Node{Title: "theirs", URL: "https://b"})}); err != nil || man.Bookmarks.Nodes["g1"].Title != "theirs" {
		t.Fatalf("bookmark swap: %v", err)
	}
	if err := swapIn(man, snapshot.ConflictEntry{Kind: "bookmark", Key: "g1", Other: json.RawMessage("null")}); err != nil {
		t.Fatal(err)
	}
	if _, ok := man.Bookmarks.Nodes["g1"]; ok || man.Bookmarks.Tombstones["g1"] == 0 {
		t.Fatal("deleting a bookmark needs a tombstone")
	}
}

func TestConflictIDStableAndDistinct(t *testing.T) {
	t.Parallel()
	a := snapshot.ConflictEntry{Kind: "pref", Key: "k", Kept: "local", Other: json.RawMessage(`1`), At: 5}
	b := a
	b.Other = json.RawMessage(`2`)
	if conflictID("common", a) != conflictID("common", a) || conflictID("common", a) == conflictID("common", b) || conflictID("common", a) == conflictID("firefox", a) {
		t.Fatal("ids must be stable and distinct")
	}
}

func TestIsText(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]bool{"": true, "plain\nüñí text": true, "a\x00b": false, "\xff\xfe": false} {
		if isText([]byte(in)) != want {
			t.Errorf("isText(%q) = %v", in, !want)
		}
	}
}

func TestFileViewCarriesMtimeAndContentID(t *testing.T) {
	t.Parallel()
	v := fileView(snapshot.FileEntry{Size: 21, MTime: 1700000000, Chunks: []string{"0123456789abcdef0123"}})
	if v.MTime != 1700000000 || v.ContentID != "0123456789ab" || v.Size != 21 || v.Body != nil {
		t.Fatalf("%+v", v)
	}
}
