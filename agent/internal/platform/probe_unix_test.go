//go:build !windows

package platform

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestParseProcLocks(t *testing.T) {
	text := "1: FLOCK  ADVISORY  WRITE 1234 08:01:131074 0 EOF\n" +
		"2: POSIX  ADVISORY  READ  77 08:01:999 0 EOF\n" +
		"3: -> FLOCK  ADVISORY  WRITE 55 00:2a:7 0 EOF\n"
	no := func(int) bool { return false }
	dev := uint64(8)<<8 | uint64(1) // 08:01
	if got, pid := parseProcLocks(text, dev, 131074, no); got != LockHeld || pid != 1234 {
		t.Errorf("a granted flock: %v %d", got, pid)
	}
	if got, _ := parseProcLocks(text, dev, 999, no); got != LockFree {
		t.Errorf("a POSIX lock is not the flock of the single-instance files: %v", got)
	}
	if got, _ := parseProcLocks(text, uint64(0x2a)<<8, 7, no); got != LockFree {
		t.Errorf("a process waiting for the lock does not hold it: %v", got)
	}
}

// btrfs and overlayfs: stat reports another device than /proc/locks does. A held lock must never read as free.
func TestInodeOnAnotherDeviceIsNeverFree(t *testing.T) {
	text := "1: FLOCK  ADVISORY  WRITE 1234 00:2c:555 0 EOF\n"
	other := uint64(0x2e) // 00:2e
	if got, pid := parseProcLocks(text, other, 555, func(p int) bool { return p == 1234 }); got != LockHeld || pid != 1234 {
		t.Errorf("confirmed through the holder's descriptors: %v %d", got, pid)
	}
	if got, _ := parseProcLocks(text, other, 555, func(int) bool { return false }); got != LockUnknown {
		t.Errorf("cannot be confirmed: %v", got)
	}
}

func TestHoldsOpen(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "x.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	fi, _ := f.Stat()
	if _, err := os.Stat("/proc/self/fd"); err != nil {
		t.Skip("no /proc")
	}
	if !holdsOpen(os.Getpid(), fi) {
		t.Fatal("this process holds it open")
	}
	other, _ := os.Stat(t.TempDir())
	if holdsOpen(os.Getpid(), other) || holdsOpen(999999999, fi) {
		t.Fatal("not held")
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

// The list can miss a line while other locks come and go: one look without the lock does not make it free.
func TestProbeLockLooksAgain(t *testing.T) {
	f := filepath.Join(t.TempDir(), "x.lock")
	if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(f)
	st := fi.Sys().(*syscall.Stat_t)
	line := fmt.Sprintf("1: FLOCK  ADVISORY  WRITE 1234 %02x:%02x:%d 0 EOF\n", devMajor(uint64(st.Dev)), devMinor(uint64(st.Dev)), st.Ino)
	looks, real := 0, readProcLocks
	defer func() { readProcLocks = real }()
	readProcLocks = func() ([]byte, error) {
		if looks++; looks <= 2 {
			return []byte("2: POSIX  ADVISORY  READ  77 08:01:999 0 EOF\n"), nil
		}
		return []byte(line), nil
	}
	if got := ProbeLock(f); got != LockHeld {
		t.Fatalf("the lock is held: %v", got)
	}
}
