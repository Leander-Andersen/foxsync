package engine

import (
	"encoding/json"
	"testing"

	"foxsync/internal/snapshot"
)

func extManifest() *snapshot.Manifest {
	return &snapshot.Manifest{
		Extensions: map[string]*snapshot.ExtRecord{
			"addon@example.org": {
				Entry:   map[string]json.RawMessage{"active": json.RawMessage("true"), "version": json.RawMessage(`"1"`)},
				Storage: map[string]snapshot.FileEntry{"|storage.js": {MTime: 5, Size: 3, Chunks: []string{"c1"}}},
			},
		},
	}
}

func TestCurrentValueForAddonKinds(t *testing.T) {
	t.Parallel()
	man := extManifest()
	cases := []struct {
		c    snapshot.ConflictEntry
		want string
	}{
		{snapshot.ConflictEntry{Kind: "extension", Key: "extension:addon@example.org#active"}, "true"},
		{snapshot.ConflictEntry{Kind: "extension", Key: "extension:addon@example.org#missing"}, "null"},
		{snapshot.ConflictEntry{Kind: "extension", Key: "gone@example.org"}, "null"},
		{snapshot.ConflictEntry{Kind: "extension-file", Key: "gone@example.org/|x"}, "null"},
	}
	for _, tc := range cases {
		got, ok := currentValue(man, tc.c)
		if !ok || string(got) != tc.want {
			t.Errorf("%s %s: got %q ok=%v want %q", tc.c.Kind, tc.c.Key, got, ok, tc.want)
		}
	}
	rec, ok := currentValue(man, snapshot.ConflictEntry{Kind: "extension", Key: "addon@example.org"})
	var r snapshot.ExtRecord
	if !ok || json.Unmarshal(rec, &r) != nil || len(r.Entry) != 2 {
		t.Errorf("record of the add-on itself: %q ok=%v", rec, ok)
	}
	f, ok := currentValue(man, snapshot.ConflictEntry{Kind: "extension-file", Key: "addon@example.org/|storage.js"})
	var fe snapshot.FileEntry
	if !ok || json.Unmarshal(f, &fe) != nil || len(fe.Chunks) != 1 || fe.Chunks[0] != "c1" {
		t.Errorf("storage file: %q ok=%v", f, ok)
	}
}

func TestStampSwappedDatesAddonSwaps(t *testing.T) {
	t.Parallel()
	for _, c := range []snapshot.ConflictEntry{
		{Kind: "extension", Key: "extension:addon@example.org#active"},
		{Kind: "extension-file", Key: "addon@example.org/|storage.js"},
	} {
		man := extManifest()
		stampSwapped(man, c)
		if man.ChangedAt["extension:addon@example.org"] == 0 {
			t.Errorf("%s: swap not stamped: %v", c.Kind, man.ChangedAt)
		}
	}
}
