package release

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"foxsync/internal/platform"
)

// shellScripts skips where the made-up installed programs, shell scripts, cannot run.
func shellScripts(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the installed programs of this test are shell scripts")
	}
}

func put(t *testing.T, path, content string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

// A newer program that is slow to answer `version` (a loaded computer, an antivirus scan) is not replaced by an older one.
func TestNewerProgramThatAnswersSlowly(t *testing.T) {
	shellScripts(t)
	u, m, dir := installSetup(t, false)
	newer := "#!/bin/sh\nsleep 6\necho 'foxsync 9.9.9 (commit x)'\n"
	put(t, filepath.Join(dir, "foxsync.exe"), newer)
	r, err := u.InstallInto(context.Background(), m, dir)
	if content(t, filepath.Join(dir, "foxsync.exe")) != newer {
		t.Fatalf("9.9.9 was replaced by %s: %+v %v", m.Version, r, err)
	}
}

func TestSilentProgramIsNotReplaced(t *testing.T) {
	shellScripts(t)
	u, m, dir := installSetup(t, false)
	old := versionTimeout
	versionTimeout = 200 * time.Millisecond
	defer func() { versionTimeout = old }()
	hung := "#!/bin/sh\nsleep 2\n"
	put(t, filepath.Join(dir, "foxsync.exe"), hung)
	if _, err := u.InstallInto(context.Background(), m, dir); err == nil || content(t, filepath.Join(dir, "foxsync.exe")) != hung {
		t.Fatal("replaced a program of unknown version", err)
	}
}

// foxsync.exe gone (quarantined), a newer foxsyncw.exe there; or a damaged program with a newer version written down.
func TestNewerWindowlessProgramAlone(t *testing.T) {
	shellScripts(t)
	u, m, dir := installSetup(t, false)
	newer := "#!/bin/sh\necho 'foxsync 9.9.9 (commit x)'\n"
	put(t, filepath.Join(dir, "foxsyncw.exe"), newer)
	r, err := u.InstallInto(context.Background(), m, dir)
	if err == nil || !strings.Contains(err.Error(), "9.9.9") || content(t, filepath.Join(dir, "foxsyncw.exe")) != newer {
		t.Fatalf("%+v %v", r, err)
	}
	u, m, dir = installSetup(t, false)
	put(t, filepath.Join(dir, "foxsync.exe"), "damaged")
	put(t, filepath.Join(dir, "foxsync.pair"), "9.9.9\n")
	if _, err := u.InstallInto(context.Background(), m, dir); err == nil || content(t, filepath.Join(dir, "foxsync.exe")) != "damaged" {
		t.Fatal("an older version took the place of a newer one", err)
	}
}

// Two setups at once take turns, and what a killed one left is removed after a day.
func TestInstallIntoWaitsAndCleansUp(t *testing.T) {
	u, m, dir := installSetup(t, false)
	os.MkdirAll(dir, 0o755)
	left, fresh := filepath.Join(dir, ".foxsync-update-1"), filepath.Join(dir, ".foxsync-update-2")
	put(t, left, "x")
	put(t, fresh, "x")
	os.Chtimes(left, time.Now().Add(-48*time.Hour), time.Now().Add(-48*time.Hour))
	unlock, err := platform.LockDir(dir) // another setup is at work
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := u.InstallInto(context.Background(), m, dir); done <- err }()
	select {
	case err := <-done:
		t.Fatal("did not wait", err)
	case <-time.After(300 * time.Millisecond):
	}
	unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(left); err == nil {
		t.Error("the old download stays")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Error("a running download was removed")
	}
}
