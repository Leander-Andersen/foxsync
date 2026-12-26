//go:build !windows

package platform

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestPidAlive(t *testing.T) {
	if !PidAlive(os.Getpid()) {
		t.Fatal("this process must be alive")
	}
	if PidAlive(0) || PidAlive(-5) || PidAlive(999999999) {
		t.Fatal("impossible pids must not be alive")
	}
}

func TestLockFileExclusiveAndReleasable(t *testing.T) {
	name := filepath.Join(t.TempDir(), "x.lock")
	a, err := os.OpenFile(name, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := os.OpenFile(name, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := LockFile(a, false); err != nil {
		t.Fatal(err)
	}
	if err := LockFile(b, false); !errors.Is(err, ErrWouldBlock) {
		t.Fatalf("second lock must report ErrWouldBlock, got %v", err)
	}
	UnlockFile(a)
	if err := LockFile(b, false); err != nil {
		t.Fatalf("lock after release: %v", err)
	}
	UnlockFile(b)
}

func TestFileHeldFalseForPlainFile(t *testing.T) {
	name := filepath.Join(t.TempDir(), "parent.lock")
	if err := os.WriteFile(name, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if held, err := FileHeld(name); err != nil || held {
		t.Fatalf("held=%v err=%v", held, err)
	}
	if _, err := FileHeld(name + ".missing"); err == nil {
		t.Fatal("a missing file is an error (the caller skips it)")
	}
}

func TestDetachStartsOwnSession(t *testing.T) {
	c := exec.Command("true")
	Detach(c)
	if c.SysProcAttr == nil || !c.SysProcAttr.Setsid {
		t.Fatal("Detach must set Setsid on Linux")
	}
}

func TestHolderLookupIsAWindowsOnlyFeature(t *testing.T) {
	if pids, err := FileHolders("x"); pids != nil || err != nil {
		t.Fatal("must report nothing")
	}
	if _, err := ImageName(os.Getpid()); err == nil {
		t.Fatal("not supported on Linux")
	}
}
