package merge

import (
	"testing"

	"foxsync/internal/snapshot"
)

func TestMergeRefusesLayersOfTwoFamilies(t *testing.T) {
	chrome := man(chromeTree(t), nil)
	other := &snapshot.Manifest{V: 2, Layer: "common", Files: map[string]snapshot.FileEntry{}}
	if _, err := Merge(nil, chrome, other, Options{Now: 1}); err == nil {
		t.Fatal("a Chromium layer merged with a Firefox one")
	}
	if _, err := Merge(nil, other, chrome, Options{Now: 1}); err == nil {
		t.Fatal("a Firefox layer merged with a Chromium one")
	}
}
