//go:build !windows

package platform

import (
	"os"
	"syscall"
)

// ExclusivelyLocked says whether another process holds a SQLite database in a way that keeps readers out (a write lock
// on the bytes every reader locks). It only asks; no lock is taken.
func ExclusivelyLocked(db string) bool {
	f, err := os.Open(db)
	if err != nil {
		return false
	}
	defer f.Close()
	fl := syscall.Flock_t{Type: syscall.F_RDLCK, Start: 0x40000002, Len: 510} // SQLite's SHARED_FIRST, SHARED_SIZE
	return syscall.FcntlFlock(f.Fd(), syscall.F_GETLK, &fl) == nil && fl.Type != syscall.F_UNLCK
}
