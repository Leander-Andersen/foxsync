// Package platform holds the few operating-system calls the agent needs that differ between Linux and
// Windows (DESIGN section 52): is a process alive, ask a browser to close, detach a child, re-execute
// ourselves, lock a file, probe whether a browser holds a lock file. Each function has one
// implementation per OS (platform_unix.go, platform_windows.go); everything above this package is
// OS-neutral.
package platform

import "errors"

// ErrWouldBlock is returned by LockFile when wait is false and another process holds the lock.
var ErrWouldBlock = errors.New("lock held by another process")
