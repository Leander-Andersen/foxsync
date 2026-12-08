package merge

import (
	"testing"

	"foxsync/internal/snapshot"
)

func TestLookMerge(t *testing.T) {
	wf := &snapshot.Look{Avatar: "flower", ThemeID: "firefox-compact-dark@mozilla.org", ThemeFg: "rgb(1,1,1)", ThemeBg: "rgb(2,2,2)", From: "Waterfox on A"}
	ff := &snapshot.Look{Avatar: "book", ThemeID: "default-theme@mozilla.org", From: "Firefox on B"}
	mk := func(l *snapshot.Look) *snapshot.Manifest {
		return &snapshot.Manifest{V: snapshot.ManifestVersion, Layer: "common", Look: l}
	}

	// both copies had their own look before they were synced: remote kept, local recorded
	r, err := Merge(nil, mk(ff), mk(wf), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !r.Manifest.Look.Same(wf) || len(r.New) != 1 || r.New[0].Kind != "look" || r.New[0].Kept != "remote" {
		t.Fatalf("conflict: look %+v new %+v", r.Manifest.Look, r.New)
	}
	// a change on one side wins without a conflict
	changed := wf.Copy()
	changed.Avatar = "star"
	r, _ = Merge(mk(wf), mk(changed), mk(wf), Options{})
	if r.Manifest.Look.Avatar != "star" || len(r.New) != 0 {
		t.Fatalf("local change: %+v %+v", r.Manifest.Look, r.New)
	}
	r, _ = Merge(mk(wf), mk(wf), mk(changed), Options{})
	if r.Manifest.Look.Avatar != "star" || len(r.New) != 0 {
		t.Fatalf("remote change: %+v", r.Manifest.Look)
	}
	// an agent without look support (no look) never removes it
	r, _ = Merge(mk(wf), mk(nil), mk(wf), Options{})
	if !r.Manifest.Look.Same(wf) {
		t.Fatal("look dropped")
	}
	// From alone is no difference
	other := wf.Copy()
	other.From = "Waterfox on C"
	r, _ = Merge(nil, mk(other), mk(wf), Options{})
	if len(r.New) != 0 {
		t.Fatal("From made a conflict")
	}
}
