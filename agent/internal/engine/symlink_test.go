package engine

import (
	"os"
	"runtime"
	"testing"
)

// trySymlink makes a symlink. On Windows a normal user lacks the privilege to; there it reports false and the
// caller leaves out the checks that need the link. Anywhere else a failure is a real failure.
func trySymlink(t *testing.T, oldname, newname string) bool {
	t.Helper()
	if err := os.Symlink(oldname, newname); err != nil {
		if runtime.GOOS == "windows" {
			t.Logf("no symlink here (%v): the link checks are left out", err)
			return false
		}
		t.Fatal(err)
	}
	return true
}
