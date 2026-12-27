package fsutil

import (
	"os"
	"time"
)

// Rename is os.Rename that waits a moment for a file somebody else has open. On Windows a virus scanner or the search
// index opens a file right after it was written, and replacing it is refused until they are done: without the wait an
// apply would stop half-way. Elsewhere an open file never stands in the way.
func Rename(from, to string) error { return renameRetry(from, to, os.Rename, renameWait) }

const renameWait = 2 * time.Second

func renameRetry(from, to string, rename func(string, string) error, wait time.Duration) error {
	end := time.Now().Add(wait)
	for pause := 5 * time.Millisecond; ; pause = min(2*pause, 200*time.Millisecond) {
		err := rename(from, to)
		if err == nil || !heldOpen(err) || time.Now().Add(pause).After(end) {
			return err
		}
		time.Sleep(pause)
	}
}

// RenameWithin is Rename that gives up after wait: for a write that may rather be dropped than be waited for.
func RenameWithin(from, to string, wait time.Duration) error {
	return renameRetry(from, to, os.Rename, wait)
}
