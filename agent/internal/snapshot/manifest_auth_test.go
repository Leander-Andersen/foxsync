package snapshot

import (
	"bytes"
	"testing"
)

func TestStampSetsIdentityAndGenerationAboveEverything(t *testing.T) {
	m := &Manifest{V: 1, Layer: "common", Files: map[string]FileEntry{}}
	m.Stamp("PROF", "common", "SNAP1", []int64{4, 7}, 9, 1700000000)
	if m.V != 2 || m.ProfileID != "PROF" || m.Layer != "common" || m.Parent != "SNAP1" || m.Gen != 10 || m.CreatedAt != 1700000000 {
		t.Fatalf("%+v", m)
	}
	first := &Manifest{}
	first.Stamp("PROF", "common", "", nil, 0, 1)
	if first.Gen != 1 || first.Parent != "" {
		t.Fatalf("a first manifest has generation 1 and no parent: %+v", first)
	}
}

func TestCheckIdentity(t *testing.T) {
	v2 := &Manifest{}
	v2.Stamp("P", "common", "", nil, 0, 1)
	if err := v2.CheckIdentity("P", "common"); err != nil {
		t.Fatal(err)
	}
	if v2.CheckIdentity("Q", "common") == nil {
		t.Fatal("another profile must be refused")
	}
	if v2.CheckIdentity("P", "waterfox") == nil {
		t.Fatal("another layer must be refused")
	}
	bad := &Manifest{V: 2, Layer: "common", ProfileID: "P"} // generation missing
	if bad.CheckIdentity("P", "common") == nil {
		t.Fatal("a version 2 manifest without a generation is incomplete")
	}
	v1 := &Manifest{V: 1, Layer: "waterfox"}
	if v1.CheckIdentity("P", "waterfox") != nil {
		t.Fatal("a version 1 manifest of the right layer is readable")
	}
	if v1.CheckIdentity("P", "common") == nil {
		t.Fatal("a version 1 manifest of another layer must be refused")
	}
}

func TestCanonicalIgnoresIdentity(t *testing.T) {
	a := &Manifest{V: 1, Layer: "common", Prefs: map[string]any{"x": int64(1)}, Files: map[string]FileEntry{}}
	b := &Manifest{V: 1, Layer: "common", Prefs: map[string]any{"x": int64(1)}, Files: map[string]FileEntry{}}
	b.Stamp("P", "common", "S", []int64{3}, 0, 99)
	ra, _ := a.Marshal()
	rb, _ := b.Marshal()
	if bytes.Equal(ra, rb) {
		t.Fatal("the stamped manifest must differ")
	}
	if !bytes.Equal(Canonical(ra), Canonical(rb)) {
		t.Fatal("content-equal manifests must have equal canonical bytes whatever their identity")
	}
	if _, err := ParseManifest(rb); err != nil {
		t.Fatal(err)
	}
}
