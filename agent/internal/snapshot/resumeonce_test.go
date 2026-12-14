package snapshot

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"foxsync/internal/policy"
)

// foxsync's restart sets browser.sessionstore.resume_session_once and then applies the waiting snapshot; the apply
// rebuilt prefs.js from the snapshot and dropped the flag, so the browser opened its home page instead of the tabs.
func TestApplyKeepsTheRestoreTabsOnceFlag(t *testing.T) {
	prof := t.TempDir()
	if err := os.WriteFile(filepath.Join(prof, "prefs.js"), []byte(`user_pref("browser.sessionstore.resume_session_once", true);
user_pref("browser.startup.homepage", "https://example.org/old");
`), 0o600); err != nil {
		t.Fatal(err)
	}
	in := ApplyInput{ProfileDir: prof, Pol: policy.Embedded(), Blob: func(string) ([]byte, error) { return nil, nil },
		Layers: map[string]*Manifest{policy.Common: {V: 1, Layer: policy.Common, Files: map[string]FileEntry{},
			Prefs: map[string]any{"browser.startup.homepage": "https://example.org/new"}}}}
	if _, err := Materialise(in); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(prof, "prefs.js"))
	if !strings.Contains(string(b), `"browser.sessionstore.resume_session_once", true`) {
		t.Fatalf("flag dropped:\n%s", b)
	}
	if !strings.Contains(string(b), "example.org/new") {
		t.Fatalf("snapshot pref not applied:\n%s", b)
	}
	if r := policy.Embedded().ClassifyPref("browser.sessionstore.resume_session_once"); r != policy.Exclude {
		t.Fatalf("the flag must never be synced, classified %q", r)
	}
}
