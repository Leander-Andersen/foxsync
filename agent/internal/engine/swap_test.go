package engine

import (
	"encoding/json"
	"testing"

	"foxsync/internal/snapshot"
)

func TestSwappableAndSwapInForExtensions(t *testing.T) {
	t.Parallel()
	file := func(id string) snapshot.FileEntry { return snapshot.FileEntry{Size: 3, Chunks: []string{id}} }
	man := &snapshot.Manifest{Extensions: map[string]*snapshot.ExtRecord{
		"a@x": {Entry: map[string]json.RawMessage{"userDisabled": json.RawMessage("true"), "version": json.RawMessage(`"2"`)}, Storage: map[string]snapshot.FileEntry{"|storage.js": file("new")}},
	}}
	oldFile, _ := json.Marshal(file("old"))
	for _, c := range []snapshot.ConflictEntry{
		{Kind: "extension", Key: "extension:a@x#userDisabled", Other: json.RawMessage("false")},
		{Kind: "extension", Key: "a@x", Other: json.RawMessage("null")},
		{Kind: "extension-file", Key: "a@x/|storage.js", Other: oldFile},
		{Kind: "pref", Key: "k"}, {Kind: "look", Key: "look"},
	} {
		if !swappable(c) {
			t.Fatalf("%s %s should be swappable", c.Kind, c.Key)
		}
	}
	for _, c := range []snapshot.ConflictEntry{
		{Kind: "extension-file", Key: "a@x.xpi"}, {Kind: "keyed-json", Key: "containers.json#1"}, {Kind: "history", Key: "places.sqlite"},
	} {
		if swappable(c) {
			t.Fatalf("%s %s should not be swappable", c.Kind, c.Key)
		}
	}
	if err := swapIn(man, snapshot.ConflictEntry{Kind: "extension", Key: "extension:a@x#userDisabled", Other: json.RawMessage("false")}); err != nil {
		t.Fatal(err)
	}
	if string(man.Extensions["a@x"].Entry["userDisabled"]) != "false" || string(man.Extensions["a@x"].Entry["version"]) != `"2"` {
		t.Fatalf("entry %v", man.Extensions["a@x"].Entry)
	}
	if err := swapIn(man, snapshot.ConflictEntry{Kind: "extension-file", Key: "a@x/|storage.js", Other: oldFile}); err != nil {
		t.Fatal(err)
	}
	if man.Extensions["a@x"].Storage["|storage.js"].Chunks[0] != "old" {
		t.Fatalf("storage %v", man.Extensions["a@x"].Storage)
	}
	if err := swapIn(man, snapshot.ConflictEntry{Kind: "extension", Key: "a@x", Other: json.RawMessage("null")}); err != nil {
		t.Fatal(err)
	}
	if _, has := man.Extensions["a@x"]; has {
		t.Fatal("the add-on should be removed")
	}
}
