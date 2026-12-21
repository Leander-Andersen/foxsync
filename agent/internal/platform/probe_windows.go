//go:build windows

package platform

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// ProbeLock says whether a process holds the LockFileEx lock on file without taking it: a read of the locked byte fails
// with a lock violation while another handle holds the lock. A read that succeeds or ends at the end of the (empty) file
// proves nothing, so that is LockUnknown, not LockFree. A file that does not exist is not created.
func ProbeLock(file string) LockState {
	f, err := os.Open(file)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return LockFree
		}
		return LockUnknown
	}
	defer f.Close()
	var b [1]byte
	_, err = f.ReadAt(b[:], 0)
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return LockHeld
	}
	return LockUnknown
}

// LockHolderPID: Windows does not say who holds a LockFileEx lock.
func LockHolderPID(string) (int, bool) { return 0, false }
