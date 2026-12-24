package snapshot

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"foxsync/internal/policy"
)

func TestHalfFilesOfARestoreNeverBelongToTheProfile(t *testing.T) {
	dir, pol := t.TempDir(), policy.Embedded()
	old := []string{"chrome/.foxsync-tmp-1", "browser-extension-data/a@example.org/.foxsync-tmp-2", "storage/default/moz-extension+++x/idb/.foxsync-tmp-3"}
	fresh := "chrome/.foxsync-tmp-4"
	for _, rel := range append([]string{fresh, "chrome/a.css", ".foxsync-tmp-5/0"}, old...) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, rel := range old {
		at := time.Now().Add(-2 * time.Hour)
		if err := os.Chtimes(filepath.Join(dir, filepath.FromSlash(rel)), at, at); err != nil {
			t.Fatal(err)
		}
	}
	st, err := Stage(dir, t.TempDir(), pol)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Cleanup()
	if len(st.Files) != 1 || st.Files["chrome/a.css"] == nil {
		t.Fatalf("staged %v", st.Files)
	}
	for _, rel := range append(old, fresh) {
		if pol.ClassifyChromiumFile("Extensions/"+rel).Target != policy.Exclude || !Unsynced(pol, rel) {
			t.Fatalf("%s is not excluded", rel)
		}
	}

	// a snapshot of another computer that holds one: not written, and the files here are not removed
	to := t.TempDir()
	man := &Manifest{Files: map[string]FileEntry{"chrome/.foxsync-tmp-9": {Chunks: []string{}, Mode: 0o600}}}
	res, err := Materialise(ApplyInput{ProfileDir: to, Pol: pol, Layers: map[string]*Manifest{policy.Common: man}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Written != 0 || len(res.Unreceived) != 0 || !strings.Contains(strings.Join(res.Warnings, " "), "excluded path") {
		t.Fatalf("applied %+v", res)
	}

	RemoveLeftovers(dir)
	for _, rel := range append(old, ".foxsync-tmp-5") {
		if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel))); err == nil {
			t.Errorf("%s is still there", rel)
		}
	}
	for _, rel := range []string{fresh, "chrome/a.css"} {
		if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
			t.Errorf("%s was removed", rel)
		}
	}
}
