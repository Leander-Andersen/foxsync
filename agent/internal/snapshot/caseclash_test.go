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

// Dir/x is written into an existing dir/x: the walk lists the file under its old capitals and must not delete it.
func TestMaterialiseDoesNotDeleteTheFileItJustWroteUnderOtherCapitals(t *testing.T) {
	old := caseInsensitiveFS
	caseInsensitiveFS = true
	defer func() { caseInsensitiveFS = old }()
	prof := t.TempDir()
	if err := os.MkdirAll(filepath.Join(prof, "chrome"), 0o700); err != nil {
		t.Fatal(err)
	}
	// on Windows this is the very file the snapshot's chrome/userchrome.css is written to; Linux has two files, which
	// is enough to show the walk keeps the one that only differs by capitals
	if err := os.WriteFile(filepath.Join(prof, "chrome", "userChrome.css"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	in := ApplyInput{ProfileDir: prof, Pol: policy.Embedded(), Layers: map[string]*Manifest{policy.Common: {V: 1, Layer: policy.Common, Files: map[string]FileEntry{"chrome/userchrome.css": {Mode: 0o644, MTime: 1}}}},
		Blob: func(string) ([]byte, error) { return nil, nil }}
	res, err := Materialise(in)
	if err != nil {
		t.Fatal(err)
	}
	if res.Deleted != 0 {
		t.Fatalf("deleted %d files that the snapshot owns under other capitals", res.Deleted)
	}
	if _, err := os.Stat(filepath.Join(prof, "chrome", "userChrome.css")); err != nil {
		t.Fatalf("the existing file was deleted: %v", err)
	}
	// a genuinely unrelated local file is still removed
	os.WriteFile(filepath.Join(prof, "chrome", "stray.css"), nil, 0o600)
	res, _ = Materialise(in)
	if res.Deleted != 1 {
		t.Fatalf("stray file must still be removed, deleted %d", res.Deleted)
	}
}
