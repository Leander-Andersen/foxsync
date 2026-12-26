package platform

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConsoleExeForAndGUIPath(t *testing.T) {
	d := filepath.Join(string(filepath.Separator), "x", "foxsync")
	if got := ConsoleExeFor(filepath.Join(d, "foxsyncw.exe")); got != filepath.Join(d, "foxsync.exe") {
		t.Fatal(got)
	}
	if got := ConsoleExeFor(filepath.Join(d, "FOXSYNCW.EXE")); got != filepath.Join(d, "foxsync.exe") {
		t.Fatal(got)
	}
	if got := ConsoleExeFor("/usr/bin/foxsync"); got != "/usr/bin/foxsync" {
		t.Fatal("other names must pass through")
	}
	if GUIPath(filepath.Join(d, "foxsync.exe")) != filepath.Join(d, "foxsyncw.exe") || GUIPath(filepath.Join(d, "foxsyncw.exe")) != filepath.Join(d, "foxsyncw.exe") {
		t.Fatal("gui path")
	}
}

func TestBackgroundExeIsUnchangedOffWindows(t *testing.T) {
	d := t.TempDir()
	exe := filepath.Join(d, "foxsync")
	os.WriteFile(exe, nil, 0o755)
	os.WriteFile(filepath.Join(d, "foxsyncw.exe"), nil, 0o755)
	if os.PathSeparator == '/' && BackgroundExe(exe) != exe {
		t.Fatal("Linux must keep using the binary itself")
	}
}
