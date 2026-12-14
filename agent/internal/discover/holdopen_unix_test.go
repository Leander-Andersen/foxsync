//go:build !windows

package discover

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// holdProfileOpen (release lets go again) makes dir look like a profile a running browser has open: the "lock" symlink to this live pid.
func holdProfileOpen(t *testing.T, dir string) (release func()) {
	t.Helper()
	lock := filepath.Join(dir, "lock")
	if err := os.Symlink("127.0.0.1:+"+strconv.Itoa(os.Getpid()), lock); err != nil {
		t.Fatal(err)
	}
	return func() { _ = os.Remove(lock) }
}
