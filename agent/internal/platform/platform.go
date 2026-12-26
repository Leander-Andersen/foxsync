// Package platform holds the few operating-system calls the agent needs that differ between Linux and
// Windows (DESIGN section 52): is a process alive, ask a browser to close, detach a child, re-execute
// ourselves, lock a file, probe whether a browser holds a lock file. Each function has one
// implementation per OS (platform_unix.go, platform_windows.go); everything above this package is
// OS-neutral.
package platform

import (
	"errors"
	"os"
	"strconv"
	"time"
)

// ErrWouldBlock is returned by LockFile when wait is false and another process holds the lock.
var ErrWouldBlock = errors.New("lock held by another process")

// ReExecParentEnv names the environment variable that ReExec (Windows) sets for the process it starts: the pid of the
// process that is about to exit. The new process waits for it to be gone before it takes the single-instance locks
// (daemon.lock, tray.lock): Windows has no exec, so for a moment both exist, and the parent still holds the lock.
const ReExecParentEnv = "FOXSYNC_REEXEC_PARENT"

// WaitForReExecParent blocks until the process named by ReExecParentEnv has exited (at most max). Without the
// variable it returns true at once; false means the parent was still alive after max. getenv, alive and sleep are
// parameters for the tests.
func WaitForReExecParent(getenv func(string) string, alive func(int) bool, sleep func(time.Duration), max time.Duration) bool {
	v := getenv(ReExecParentEnv)
	if v == "" {
		return true
	}
	pid, err := strconv.Atoi(v)
	if err != nil || pid <= 0 || pid == os.Getpid() {
		return true
	}
	for waited := time.Duration(0); alive(pid); waited += 100 * time.Millisecond {
		if waited >= max {
			return false
		}
		sleep(100 * time.Millisecond)
	}
	return true
}

// WaitForParentAtStart is WaitForReExecParent with the real environment and a 20 second limit; it also clears the
// variable so programs started later do not inherit it.
func WaitForParentAtStart() {
	WaitForReExecParent(os.Getenv, PidAlive, time.Sleep, 20*time.Second)
	_ = os.Unsetenv(ReExecParentEnv)
}

// LockState is the answer of ProbeLock.
type LockState int

const (
	LockUnknown LockState = iota // this system cannot tell without taking the lock
	LockFree                     // nobody holds the lock (or the lock file does not exist)
	LockHeld                     // another process holds the lock
)
