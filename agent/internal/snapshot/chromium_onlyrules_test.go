//go:build unix

package snapshot

import (
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"foxsync/internal/policy"
)

// Only the files that sync are ever opened: everything else is made a named pipe, which would hang whoever opened it.
func TestChromiumOpensOnlyTheFilesItSyncs(t *testing.T) {
	dir := chromeProfile(t)
	allowed := map[string]bool{"Bookmarks": true, "Preferences": true, "History": true, "Custom Dictionary.txt": true}
	var trap []string
	if err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !allowed[d.Name()] {
			trap = append(trap, p)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	trap = append(trap, filepath.Join(dir, "Login Data For Account"), filepath.Join(dir, "Secure Preferences"), filepath.Join(dir, "Account Web Data"))
	for _, p := range trap {
		_ = os.Remove(p)
		if err := syscall.Mkfifo(p, 0o600); err != nil {
			t.Skip(err)
		}
	}
	done := make(chan error, 1)
	go func() {
		pol := policy.Embedded()
		st, err := StageChromium(dir, t.TempDir(), pol, StageOpts{})
		if err == nil {
			st.Cleanup()
			_, err = TakeSeen(dir, pol, true)
		}
		if err == nil {
			err = WalkChromium(dir, pol, func(_, abs string, _ fs.FileInfo, _ policy.Result) error { // what a backup reads
				_, err := os.ReadFile(abs)
				return err
			})
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("a file that does not sync was opened")
	}
}
