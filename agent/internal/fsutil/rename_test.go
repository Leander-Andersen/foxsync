//go:build !windows

package fsutil

import (
	"io/fs"
	"testing"
	"time"
)

func TestRenameTriesAgainOnlyWhileHeldOpen(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		held  int // answers "held open" this often
		err   error
		calls int
	}{{"free", 0, nil, 1}, {"held for a moment", 3, nil, 4}, {"other error", 0, fs.ErrNotExist, 1}} {
		n := 0
		err := renameRetry("a", "b", func(string, string) error {
			if n++; n <= c.held {
				return errHeldOpen
			}
			return c.err
		}, time.Minute)
		if err != c.err || n != c.calls {
			t.Errorf("%s: %v after %d calls", c.name, err, n)
		}
	}
	if err := renameRetry("a", "b", func(string, string) error { return errHeldOpen }, 30*time.Millisecond); err != errHeldOpen {
		t.Errorf("held for good: %v", err)
	}
}
