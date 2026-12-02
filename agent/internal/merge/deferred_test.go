package merge

import (
	"testing"

	"foxsync/internal/snapshot"
)

// A file deferred by a live push (browser held it locked) keeps the base entry in the local
// manifest: for the 3-way merge that is "local unchanged", so the other side's change wins without
// a conflict, and a deferred file the base never had (absent locally) does not delete a remote add.
func TestMergeTreatsCarriedDeferredEntryAsUnchanged(t *testing.T) {
	s := newStore()
	base := &snapshot.Manifest{V: 1, Layer: "waterfox", Files: map[string]snapshot.FileEntry{
		"content-prefs.sqlite": s.file("v1", 10),
		"other.json":           s.file("o1", 10),
	}}
	local := &snapshot.Manifest{V: 1, Layer: "waterfox", Files: map[string]snapshot.FileEntry{
		"content-prefs.sqlite": base.Files["content-prefs.sqlite"], // carried over
		"other.json":           s.file("o2", 20),                   // real local edit
	}}
	remote := &snapshot.Manifest{V: 1, Layer: "waterfox", Files: map[string]snapshot.FileEntry{
		"content-prefs.sqlite": s.file("v2", 30), // other device changed it
		"other.json":           base.Files["other.json"],
		"permissions.sqlite":   s.file("p", 30), // other device added one the local side deferred
	}}
	res, err := Merge(base, local, remote, Options{Store: s, Now: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.New) != 0 {
		t.Fatalf("spurious conflicts: %+v", res.New)
	}
	f := res.Manifest.Files
	if f["content-prefs.sqlite"].Chunks[0] != remote.Files["content-prefs.sqlite"].Chunks[0] {
		t.Error("remote change to the deferred file lost")
	}
	if f["other.json"].Chunks[0] != local.Files["other.json"].Chunks[0] {
		t.Error("local edit lost")
	}
	if _, ok := f["permissions.sqlite"]; !ok {
		t.Error("remote add deleted by an omitted (deferred, not in base) path")
	}
}
