package snapshot

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"foxsync/internal/policy"
)

// A snapshot made on Linux can hold chrome/userChrome.css and chrome/userchrome.css. On a case-insensitive file system
// (Windows) writing both would silently overwrite one: the second is skipped with a warning, the same one every time.
func TestMaterialiseSkipsPathsThatDifferOnlyByCapitalsOnCaseInsensitiveSystems(t *testing.T) {
	old := caseInsensitiveFS
	caseInsensitiveFS = true
	defer func() { caseInsensitiveFS = old }()
	prof := t.TempDir()
	files := map[string]FileEntry{}
	for _, n := range []string{"chrome/userchrome.css", "chrome/userChrome.css", "chrome/other.css"} {
		files[n] = FileEntry{Mode: 0o644, MTime: 1, Size: 0}
	}
	in := ApplyInput{ProfileDir: prof, Pol: policy.Embedded(), Layers: map[string]*Manifest{policy.Common: {V: 1, Layer: policy.Common, Files: files}},
		Blob: func(string) ([]byte, error) { return nil, nil }}
	res, err := Materialise(in)
	if err != nil {
		t.Fatal(err)
	}
	if res.Written != 2 {
		t.Fatalf("written %d, want 2 (one of the clashing pair is skipped)", res.Written)
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "differs only by capitals") {
		t.Fatalf("warnings: %v", res.Warnings)
	}
	// path order: "chrome/userChrome.css" sorts before "chrome/userchrome.css", so it is the one kept
	if _, err := os.Stat(filepath.Join(prof, "chrome", "userChrome.css")); err != nil {
		t.Fatalf("the first in path order must be kept: %v", err)
	}
	if !strings.Contains(res.Warnings[0], "skipped chrome/userchrome.css") {
		t.Fatalf("wrong one skipped: %v", res.Warnings)
	}
}

func TestMaterialiseKeepsBothOnACaseSensitiveSystem(t *testing.T) {
	if caseInsensitiveFS {
		t.Skip("Windows")
	}
	prof := t.TempDir()
	files := map[string]FileEntry{"chrome/a.css": {Mode: 0o644, MTime: 1}, "chrome/A.css": {Mode: 0o644, MTime: 1}}
	in := ApplyInput{ProfileDir: prof, Pol: policy.Embedded(), Layers: map[string]*Manifest{policy.Common: {V: 1, Layer: policy.Common, Files: files}},
		Blob: func(string) ([]byte, error) { return nil, nil }}
	res, err := Materialise(in)
	if err != nil || res.Written != 2 || len(res.Warnings) != 0 {
		t.Fatalf("%+v %v", res, err)
	}
}
