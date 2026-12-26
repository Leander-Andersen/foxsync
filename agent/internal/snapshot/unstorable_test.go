package snapshot

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"foxsync/internal/policy"
)

func withWindowsRules(t *testing.T) {
	oldN, oldC := windowsNames, caseInsensitiveFS
	windowsNames, caseInsensitiveFS = true, true
	t.Cleanup(func() { windowsNames, caseInsensitiveFS = oldN, oldC })
}

// A file made on Linux whose name Windows cannot store (chrome/a:b.css) is skipped with a warning on Windows; the
// rest of the layer is still written (it used to fail the whole layer, so prefs stopped arriving too).
func TestMaterialiseSkipsNamesWindowsCannotStore(t *testing.T) {
	withWindowsRules(t)
	prof := t.TempDir()
	files := map[string]FileEntry{}
	for _, n := range []string{"chrome/a:b.css", "chrome/CON.css", "chrome/dot.", "chrome/ok.css"} {
		files[n] = FileEntry{Mode: 0o644, MTime: 1}
	}
	in := ApplyInput{ProfileDir: prof, Pol: policy.Embedded(), Layers: map[string]*Manifest{policy.Common: {V: 1, Layer: policy.Common, Files: files}},
		Blob: func(string) ([]byte, error) { return nil, nil }}
	res, err := Materialise(in)
	if err != nil {
		t.Fatal(err)
	}
	if res.Written != 1 {
		t.Fatalf("written %d, want 1", res.Written)
	}
	if _, err := os.Stat(filepath.Join(prof, "chrome", "ok.css")); err != nil {
		t.Fatal(err)
	}
	if len(res.Warnings) != 3 || !strings.Contains(strings.Join(res.Warnings, "\n"), "skipped chrome/a:b.css: this system cannot store") {
		t.Fatalf("warnings: %v", res.Warnings)
	}
}

// A manifest holding such a name is still valid everywhere (validation is the same on every system).
func TestParseManifestAcceptsNamesOnlyWindowsRejects(t *testing.T) {
	m := &Manifest{V: MinManifestVersion, Layer: policy.Common, Files: map[string]FileEntry{"chrome/a:b.css": {Mode: 0o644}}}
	b, _ := m.Marshal()
	if _, err := ParseManifest(b); err != nil {
		t.Fatal(err)
	}
	bad := &Manifest{V: MinManifestVersion, Layer: policy.Common, Files: map[string]FileEntry{"../x": {Mode: 0o644}}}
	b, _ = bad.Marshal()
	if _, err := ParseManifest(b); err == nil {
		t.Fatal("a path leaving the profile must still be refused")
	}
}

// A push from Windows must not delete what it could not write: base entries with such names, and the skipped half of
// a case clash, are carried. A rename that only changes capitals is a real change.
func TestCarryUnstorable(t *testing.T) {
	withWindowsRules(t)
	e := func(s string) FileEntry { return FileEntry{Mode: 0o644, Size: int64(len(s)) * 10} }
	base := &Manifest{Files: map[string]FileEntry{
		"chrome/a:b.css": e("1"), "chrome/userChrome.css": e("2"), "chrome/userchrome.css": e("3"),
		"chrome/README": e("4"), "chrome/gone.css": e("5"),
	}}
	man := &Manifest{Files: map[string]FileEntry{"chrome/userChrome.css": e("2"), "chrome/Readme": e("4")}}
	CarryUnstorable(man, base)
	for _, want := range []string{"chrome/a:b.css", "chrome/userchrome.css"} {
		if got, ok := man.Files[want]; !ok || got.Size != base.Files[want].Size {
			t.Errorf("%s not carried", want)
		}
	}
	for _, not := range []string{"chrome/README", "chrome/gone.css"} {
		if _, ok := man.Files[not]; ok {
			t.Errorf("%s carried, but it was a real rename/delete", not)
		}
	}
}
