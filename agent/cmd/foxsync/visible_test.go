package main

import (
	"io"
	"testing"

	"foxsync/internal/state"
	"foxsync/internal/tray"
)

// On Windows the background sync always has its icon, and the icon's Quit ends the sync too.
func TestWindowsIconGoesWithTheSync(t *testing.T) {
	t.Setenv("FOXSYNC_HOME", t.TempDir())
	t.Setenv("FOXSYNC_NO_AUTOREPAIR", "")
	st, err := state.Open()
	if err != nil {
		t.Fatal(err)
	}
	g, s, e := goos, startTray, exePath
	t.Cleanup(func() { goos, startTray, exePath = g, s, e })
	exePath = "/x/foxsync"
	started := 0
	startTray = func(string) error { started++; return nil }
	goos = "linux"
	var o tray.Options
	trayIsTheProgram(&o, st, io.Discard)
	showTray(st, io.Discard)
	if o.OnQuit != nil || o.EnsureNow || started != 0 {
		t.Fatal("Linux is as before")
	}
	goos = "windows"
	trayIsTheProgram(&o, st, io.Discard)
	showTray(st, io.Discard)
	if o.OnQuit == nil || !o.EnsureNow || started != 1 {
		t.Fatalf("%v %v %d", o.OnQuit != nil, o.EnsureNow, started)
	}
	unlock, err := st.TryLock("tray.lock")
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	showTray(st, io.Discard)
	if started != 1 {
		t.Fatal("a second icon was started")
	}
}
