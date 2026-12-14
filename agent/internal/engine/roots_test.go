package engine

import (
	"path/filepath"
	"runtime"
	"testing"
)

// ffRoot is where discovery looks for the Firefox profile root under home on this OS. On Windows that is below
// %APPDATA%, which FOXSYNC_HOME (set here) moves inside home so a test never reads the real one.
func ffRoot(t *testing.T, home string) string {
	t.Helper()
	t.Setenv("FOXSYNC_HOME", home)
	if runtime.GOOS == "windows" {
		return filepath.Join(home, "AppData", "Roaming", "Mozilla", "Firefox")
	}
	return filepath.Join(home, ".mozilla", "firefox")
}
