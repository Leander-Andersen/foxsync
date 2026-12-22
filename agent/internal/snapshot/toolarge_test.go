package snapshot

import (
	"os"
	"path/filepath"
	"testing"

	"foxsync/internal/places"
	"foxsync/internal/policy"
)

func TestTooLargeChromiumFilesKeepTheBaseEntry(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"Preferences", "Bookmarks", "Custom Dictionary.txt"} {
		p := filepath.Join(dir, n)
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(p, maxFileSize()+1); err != nil {
			t.Fatal(err)
		}
	}
	st, err := StageChromium(dir, t.TempDir(), policy.Embedded(), StageOpts{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Cleanup()
	base := &Manifest{Prefs: map[string]any{"a": "1"}, Bookmarks: &places.Tree{}, Files: map[string]FileEntry{"Custom Dictionary.txt": {Size: 1}}}
	man := &Manifest{Files: map[string]FileEntry{}}
	st.CarryDeferred(man, base, policy.Common)
	if len(man.Files) != 1 || len(man.Prefs) != 1 || man.Bookmarks == nil {
		t.Fatalf("not carried: %+v", man)
	}
	if got := st.SkippedFor(policy.Common); len(got) == 0 {
		t.Fatal("nothing reported")
	}
}
