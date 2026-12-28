package main

import (
	"os"
	"path/filepath"
	"testing"

	"foxsync/internal/platform"
)

func TestLeaveOwnFolder(t *testing.T) {
	install, other, home := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	exe := filepath.Join(install, "foxsyncw.exe")
	same := func(a, b string) bool {
		x, errA := os.Stat(a)
		y, errB := os.Stat(b)
		return errA == nil && errB == nil && os.SameFile(x, y)
	}
	check := func(what, from, goos, want string) {
		t.Helper()
		t.Chdir(from)
		leaveOwnFolder(exe, goos)
		if !same(".", want) {
			wd, _ := os.Getwd()
			t.Errorf("%s: in %s, want %s", what, wd, want)
		}
	}
	check("a person's own copy", install, "windows", install)
	if err := os.WriteFile(filepath.Join(install, platform.SystemMarker), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	check("the starter in its folder", install, "windows", home)
	check("the starter elsewhere", other, "windows", other)
	check("not on Linux", install, "linux", install)
}
