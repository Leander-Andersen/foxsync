package snapshot

import (
	"os"
	"path/filepath"
	"testing"

	"foxsync/internal/crypt"
	"foxsync/internal/policy"
)

// A policy that hangs a chrome* handler on another file (any letter case) must not make a raw file of it.
func TestChromeHandlersNeverMakeRawFiles(t *testing.T) {
	dir := chromeProfile(t)
	pol := mustParse(t, `{"version":1,"retention":{"keep_all_days":1,"keep_daily_days":1},"rules":[{"match":"file:**","target":"native"}],
		"chromium_rules":[{"match":"file:Custom Dictionary.txt","target":"common","handler":"ChromePrefs"},{"match":"file:History","target":"native","handler":"CHROMEBOOKMARKS"},{"match":"file:Bookmarks","target":"common","handler":"ChromeHistory"}]}`)
	st, err := StageChromium(dir, t.TempDir(), pol, StageOpts{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Cleanup()
	if len(st.Files) != 0 {
		t.Fatalf("raw files staged: %v", st.Files)
	}
	if st.Bookmarks != nil {
		t.Fatal("Bookmarks with a handler that is not its own is skipped, not read")
	}
	for _, c := range []struct{ h, rel string }{{"chromeprefs", "Preferences"}, {"ChromeBookmarks", "Bookmarks"}, {"chromehistory", "History"}} {
		if rawChromeHandler(c.h, c.rel) {
			t.Errorf("%s on %s is its own", c.h, c.rel)
		}
	}
	if !rawChromeHandler("chromeprefs", "Custom Dictionary.txt") || !rawChromeHandler("Chromewhatever", "History") || rawChromeHandler("", "History") || rawChromeHandler("prefs", "x") {
		t.Error("rawChromeHandler")
	}
}

// A file whose rule puts it in the native layer is not taken from the common one (and the other way round).
func TestMaterialiseChromiumSkipsFilesInTheWrongLayer(t *testing.T) {
	src := chromeProfile(t)
	pol := policy.Embedded()
	keys, _ := crypt.DeriveKeys(crypt.MasterKey{7})
	st, err := StageChromium(src, t.TempDir(), pol, StageOpts{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Cleanup()
	native, nrefs, _ := BuildLayer(st, "chromium", policy.Native, keys)
	common, crefs, _ := BuildLayer(st, "common", policy.Common, keys)
	store := map[string][]byte{}
	for _, refs := range [][]ChunkRef{crefs, nrefs} {
		for _, r := range refs {
			pt, _ := r.Read()
			ct, _ := keys.SealBlob(pt)
			store[r.ID] = ct
		}
	}
	// History (native by rule) smuggled into the common layer, and a dictionary into the native one
	common.Files["History"] = native.Files["History"]
	native.Files["Custom Dictionary.txt"] = common.Files["Custom Dictionary.txt"]
	dst := filepath.Join(t.TempDir(), "Default")
	if err := os.MkdirAll(dst, 0o700); err != nil {
		t.Fatal(err)
	}
	res, err := MaterialiseChromium(ApplyInput{ProfileDir: dst, Pol: pol, Layers: map[string]*Manifest{policy.Common: common}, Blob: func(id string) ([]byte, error) { return keys.OpenBlob(id, store[id]) }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dst, "History")); err == nil {
		t.Error("a file of the native layer was written from the common layer")
	}
	if _, err := os.Stat(filepath.Join(dst, "Custom Dictionary.txt")); err != nil {
		t.Error("the common file itself must be written")
	}
	if len(res.Warnings) == 0 {
		t.Error("a warning says it was ignored")
	}
}
