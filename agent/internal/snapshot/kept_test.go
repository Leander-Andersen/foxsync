package snapshot

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"foxsync/internal/places"
	"foxsync/internal/policy"
)

// A Chromium profile: files too large to sync are neither written nor removed, nor are unreadable ones.
func TestApplyingToChromiumLeavesWhatIsInNoSnapshot(t *testing.T) {
	t.Setenv("FOXSYNC_TEST", "1")
	t.Setenv("FOXSYNC_TEST_MAX_FILE_BYTES", "100")
	dir := t.TempDir()
	big := strings.Repeat("x", 101)
	names := []string{"Preferences", "Bookmarks", "History", "Custom Dictionary.txt"}
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(big), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	entry := FileEntry{Size: 0, Chunks: []string{}}
	in := ApplyInput{ProfileDir: dir, Pol: policy.Embedded(), Blob: func(string) ([]byte, error) { return nil, nil },
		Layers: map[string]*Manifest{
			policy.Common: {Files: map[string]FileEntry{"Custom Dictionary.txt": entry}, Bookmarks: &places.Tree{}, Prefs: map[string]any{"a": "1"}},
			policy.Native: {Files: map[string]FileEntry{"History": entry}},
		}}
	res, err := MaterialiseChromium(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if b, err := os.ReadFile(filepath.Join(dir, n)); err != nil || string(b) != big {
			t.Errorf("%s changed: %q %v", n, b, err)
		}
	}
	if len(res.Kept) != len(names) {
		t.Errorf("kept = %q", res.Kept)
	}
	// not in the snapshot: stays when it could not be staged, goes otherwise
	p := filepath.Join(dir, "Custom Dictionary.txt")
	if err := os.WriteFile(p, []byte("small"), 0o600); err != nil {
		t.Fatal(err)
	}
	in.Layers = map[string]*Manifest{policy.Common: {Files: map[string]FileEntry{}}}
	in.Unstageable = map[string]string{"Custom Dictionary.txt": "cannot be read"}
	if _, err := MaterialiseChromium(in); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); err != nil {
		t.Error("removed a file that could not be staged")
	}
}

// An extension that was removed elsewhere keeps the parts that are in no snapshot.
func TestARemovedExtensionKeepsWhatIsTooLarge(t *testing.T) {
	t.Setenv("FOXSYNC_TEST", "1")
	t.Setenv("FOXSYNC_TEST_MAX_FILE_BYTES", "500")
	const uuid = "11111111-2222-3333-4444-555555555555"
	storage := "storage/default/moz-extension+++" + uuid + "/idb/"
	for _, bigXPI := range []bool{true, false} {
		dir := t.TempDir()
		files := map[string]string{
			"prefs.js":                     `user_pref("extensions.webextensions.uuids", "{\"a@example.org\":\"` + uuid + `\"}");` + "\n",
			"extensions.json":              `{"schemaVersion":37,"addons":[{"id":"a@example.org","location":"app-profile"}]}`,
			"extensions/a@example.org.xpi": "pkg",
			storage + "big.bin":            strings.Repeat("x", 501),
			storage + "small.bin":          "s",
		}
		if bigXPI {
			files["extensions/a@example.org.xpi"] = strings.Repeat("x", 501)
		}
		for rel, b := range files {
			p := filepath.Join(dir, filepath.FromSlash(rel))
			_ = os.MkdirAll(filepath.Dir(p), 0o700)
			if err := os.WriteFile(p, []byte(b), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := Materialise(ApplyInput{ProfileDir: dir, Pol: policy.Embedded(), Layers: map[string]*Manifest{policy.Common: {Files: map[string]FileEntry{}}}}); err != nil {
			t.Fatal(err)
		}
		has := func(rel string) bool {
			_, err := os.Stat(filepath.Join(dir, filepath.FromSlash(rel)))
			return err == nil
		}
		if !has(storage + "big.bin") {
			t.Errorf("bigXPI=%v: the large storage file was removed", bigXPI)
		}
		if has("extensions/a@example.org.xpi") != bigXPI || has(storage+"small.bin") != bigXPI {
			t.Errorf("bigXPI=%v: package %v, small file %v", bigXPI, has("extensions/a@example.org.xpi"), has(storage+"small.bin"))
		}
	}
}

// places.sqlite left out of a snapshot (too large, or held by the browser): the bookmarks are the base's.
func TestBookmarksAreCarriedWithoutPlaces(t *testing.T) {
	st := &Staged{Deferred: []DeferredFile{{Rel: "places.sqlite", Target: policy.Native, Reason: "larger"}}}
	base := &Manifest{Bookmarks: &places.Tree{}}
	man := &Manifest{Files: map[string]FileEntry{}}
	st.CarryDeferred(man, base, policy.Common)
	if man.Bookmarks == nil {
		t.Fatal("the bookmarks would be uploaded as gone")
	}
}

// Storage files that were not received stay so when the whole extension is kept later.
func TestKeptKeysOfAnExtensionKeepItsEarlierStorageFiles(t *testing.T) {
	had := map[string]json.RawMessage{"s:a@example.org\x00|f": NoEntry}
	old := &Manifest{Extensions: map[string]*ExtRecord{"a@example.org": {}}}
	got := KeptKeys([]string{"extensions/a@example.org.xpi"}, nil, old, nil, had)
	if !slices.Equal(got, []string{"s:a@example.org\x00|f", "x:a@example.org"}) {
		t.Fatalf("%q", got)
	}
}

// With a settings file that stays, an extension without a storage id here did not get its storage.
func TestStorageThatCouldNotBePlacedCountsAsNotReceived(t *testing.T) {
	t.Setenv("FOXSYNC_TEST", "1")
	t.Setenv("FOXSYNC_TEST_MAX_FILE_BYTES", "10")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "prefs.js"), []byte(strings.Repeat("x", 11)), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := Materialise(ApplyInput{ProfileDir: dir, Pol: policy.Embedded(), Blob: func(string) ([]byte, error) { return nil, nil },
		Layers: map[string]*Manifest{policy.Common: {Extensions: map[string]*ExtRecord{"a@example.org": {Storage: map[string]FileEntry{"|f": {}}}}}}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(res.KeptPaths, "extensions/a@example.org.xpi") {
		t.Fatalf("%q", res.KeptPaths)
	}
}
