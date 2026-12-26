package snapshot

import (
	"bytes"
	"testing"
)

// An empty file whose entry lists no chunks as null is the same as one that lists them as []: no new version.
func TestAnEmptyFileHasOneForm(t *testing.T) {
	raw := func(chunks []string) []byte {
		b, err := (&Manifest{V: ManifestVersion, Layer: "common", Files: map[string]FileEntry{"user.js": {Mode: 0o600, Chunks: chunks}}}).Marshal()
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	if a, b := raw(nil), raw([]string{}); !bytes.Equal(a, b) {
		t.Errorf("two forms:\n%s\n%s", a, b)
	}
	old := bytes.Replace(raw(nil), []byte(`"chunks":[]`), []byte(`"chunks":null`), 1) // as earlier versions wrote it
	if !bytes.Equal(Canonical(old), Canonical(raw(nil))) {
		t.Error("a manifest of an earlier version counts as changed")
	}
}
