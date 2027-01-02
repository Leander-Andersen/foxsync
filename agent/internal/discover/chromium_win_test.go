package discover

import (
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
)

func TestChromiumOnWindowsListsItsFoldersAndCanBeSwitchedOff(t *testing.T) {
	t.Setenv("FOXSYNC_HOME", t.TempDir())
	home := t.TempDir()
	extra := []Root{{filepath.Join(home, "extra"), Brave}}
	if !ChromiumOnWindows {
		t.Fatal("Chromium on Windows must be on")
	}
	ChromiumOnWindows = false
	t.Cleanup(func() { ChromiumOnWindows = true })
	if chromiumRootsFor("windows", home, extra) != nil {
		t.Fatal("switched off, nothing of the family may be looked for")
	}
	ChromiumOnWindows = true
	got := map[string]string{}
	for _, r := range chromiumRootsFor("windows", home, nil) {
		got[r.Family] = r.Path
	}
	for b, want := range map[string]string{
		Chrome:  "AppData/Local/Google/Chrome/User Data",
		Brave:   "AppData/Local/BraveSoftware/Brave-Browser/User Data",
		Edge:    "AppData/Local/Microsoft/Edge/User Data",
		Opera:   "AppData/Roaming/Opera Software/Opera Stable",
		OperaGX: "AppData/Roaming/Opera Software/Opera GX Stable",
	} {
		if got[b] != filepath.Join(home, filepath.FromSlash(want)) {
			t.Errorf("%s: %s", b, got[b])
		}
	}
}

func TestChromiumLockfile(t *testing.T) {
	for name, c := range map[string]struct {
		err  error
		held bool
	}{
		"no lockfile": {fs.ErrNotExist, false},
		"left behind": {nil, false},
		"held":        {errors.New("sharing violation"), true},
	} {
		var asked []string
		held, _ := chromiumLockfileHeld("root", func(p string) error { asked = append(asked, p); return c.err })
		if held != c.held || len(asked) != 1 || asked[0] != filepath.Join("root", "lockfile") {
			t.Errorf("%s: %v %v", name, held, asked)
		}
	}
}
