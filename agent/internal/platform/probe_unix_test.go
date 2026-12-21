//go:build !windows

package platform

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseProcLocks(t *testing.T) {
	text := "1: FLOCK  ADVISORY  WRITE 1234 08:01:131074 0 EOF\n" +
		"2: POSIX  ADVISORY  READ  77 08:01:999 0 EOF\n" +
		"3: -> FLOCK  ADVISORY  WRITE 55 00:2a:7 0 EOF\n"
	dev := uint64(8)<<8 | uint64(1) // 08:01
	if got := parseProcLocks(text, dev, 131074); got != LockHeld {
		t.Errorf("a granted flock: %v", got)
	}
	if got := parseProcLocks(text, dev, 999); got != LockFree {
		t.Errorf("a POSIX lock is not the flock of the single-instance files: %v", got)
	}
	if got := parseProcLocks(text, uint64(0x2a)<<8, 7); got != LockFree {
		t.Errorf("a process waiting for the lock does not hold it: %v", got)
	}
	if got := parseProcLocks(text, uint64(9)<<8|1, 131074); got != LockFree {
		t.Errorf("another device: %v", got)
	}
}

func TestProbeLockSeesAHeldLockWithoutTakingIt(t *testing.T) {
	f := filepath.Join(t.TempDir(), "x.lock")
	if got := ProbeLock(f); got != LockFree {
		t.Fatalf("a file that is not there: %v", got)
	}
	if _, err := os.Stat(f); err == nil {
		t.Fatal("the probe created the file")
	}
	h, err := os.OpenFile(f, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if got := ProbeLock(f); got == LockUnknown {
		t.Skip("no /proc/locks here")
	} else if got != LockFree {
		t.Fatalf("unlocked file: %v", got)
	}
	if err := LockFile(h, false); err != nil {
		t.Fatal(err)
	}
	if got := ProbeLock(f); got != LockHeld {
		t.Fatalf("locked file: %v", got)
	}
	UnlockFile(h)
	if got := ProbeLock(f); got != LockFree {
		t.Fatalf("after unlock: %v", got)
	}
	// the probe took nothing: the lock is free to take
	h2, _ := os.OpenFile(f, os.O_RDWR, 0)
	defer h2.Close()
	if err := LockFile(h2, false); err != nil {
		t.Fatalf("the probe left the lock taken: %v", err)
	}
}
