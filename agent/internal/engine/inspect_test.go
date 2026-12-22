package engine

import (
	"encoding/json"
	"testing"

	"foxsync/internal/snapshot"
)

func TestExtSizesHeaviestFirst(t *testing.T) {
	t.Parallel()
	man := &snapshot.Manifest{Extensions: map[string]*snapshot.ExtRecord{
		"small@x": {Entry: map[string]json.RawMessage{"defaultLocale": json.RawMessage(`{"name":"Small One"}`)}, XPI: &snapshot.FileEntry{Size: 100}},
		"big@x": {
			XPI:     &snapshot.FileEntry{Size: 1 << 20},
			Storage: map[string]snapshot.FileEntry{"|idb/a.sqlite": {Size: 50 << 20}, "|storage.js": {Size: 10}},
		},
	}}
	got := ExtSizes(man)
	if len(got) != 2 || got[0].ID != "big@x" || got[1].ID != "small@x" {
		t.Fatalf("order: %+v", got)
	}
	if got[0].Name != "big@x" || got[1].Name != "Small One" {
		t.Errorf("names: %q %q", got[0].Name, got[1].Name)
	}
	if got[0].XPI != 1<<20 || got[0].Storage != 50<<20+10 || got[0].StorageFiles != 2 {
		t.Errorf("sizes: %+v", got[0])
	}
	if humanBytes(50<<20) != "50.0 MiB" {
		t.Errorf("humanBytes: %s", humanBytes(50<<20))
	}
}
