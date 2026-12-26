package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Closed through Restart Manager, Firefox on Windows leaves resume_session_once=true together with
// resuming_after_os_restart=true; the second makes it restore the tabs only when Windows restarts it, so a start by
// foxsync only offered "Open previous tabs?". setResumeOnce must remove it even though the first flag is already set.
func TestSetResumeOnceClearsTheOSRestartFlag(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pp := filepath.Join(dir, "prefs.js")
	os.WriteFile(pp, []byte(`user_pref("browser.sessionstore.resume_session_once", true);
user_pref("browser.sessionstore.resuming_after_os_restart", true);
user_pref("browser.startup.homepage", "https://example.org/");
`), 0o600)
	if err := setResumeOnce(dir); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(pp)
	s := string(b)
	if strings.Contains(s, "resuming_after_os_restart") {
		t.Fatalf("OS-restart flag kept:\n%s", s)
	}
	if !strings.Contains(s, `"browser.sessionstore.resume_session_once", true`) || !strings.Contains(s, "example.org") {
		t.Fatalf("other prefs lost:\n%s", s)
	}
}
