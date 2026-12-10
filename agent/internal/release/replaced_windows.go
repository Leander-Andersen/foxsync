//go:build windows

package release

import (
	"os"
	"sync"
	"time"

	"foxsync/internal/platform"
)

var (
	startOnce sync.Once
	startSnap fileSnap
)

// Replaced reports whether the program file was replaced on disk after this process started (foxsync update, a
// rollback, an installer run). A running .exe cannot be overwritten, so there is no "deleted image" to look at: the
// console program foxsync.exe (the file an update replaces; the window-less copy is made from it) is compared with a
// snapshot of its size and modification time taken at the first call, which the daemon and the GUI server make at start.
func Replaced(exe string) bool {
	if exe == "" {
		return false
	}
	console := platform.ConsoleExeFor(exe)
	startOnce.Do(func() {
		if self, err := os.Executable(); err == nil {
			startSnap, _ = snapOf(platform.ConsoleExeFor(self))
		}
	})
	return changedSince(startSnap, console, time.Now())
}
