package snapshot

// prefs.js cannot be read for a moment (on Windows: a virus scanner holds the file foxsync
// has just written). chmod 000 stands in for that here.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnreadablePrefsAreNotReplaced(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "prefs.js")
	_ = os.WriteFile(p, []byte("user_pref(\"browser.startup.homepage\", \"https://example.org\");\nuser_pref(\"extensions.webextensions.uuids\", \"{}\");\n"), 0o600)
	_ = os.Chmod(p, 0)
	changed, err := ActivateTheme(dir, "firefox-compact-dark@mozilla.org")
	_ = os.Chmod(p, 0o600)
	b, _ := os.ReadFile(p)
	t.Logf("changed=%v err=%v\n%s", changed, err, b)
	if !strings.Contains(string(b), "homepage") {
		t.Error("all settings of the profile are gone")
	}
}
