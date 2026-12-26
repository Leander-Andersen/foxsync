package discover

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRootsForWindows(t *testing.T) {
	app := filepath.Join(string(filepath.Separator), "u", "alice", "AppData", "Roaming")
	rs := rootsFor("windows", filepath.Join(string(filepath.Separator), "u", "alice"), app)
	want := []Root{
		{filepath.Join(app, "Mozilla", "Firefox"), Firefox},
		{filepath.Join(app, "Waterfox", "Waterfox"), Waterfox},
		{filepath.Join(app, "Waterfox"), Waterfox},
	}
	if len(rs) != len(want) {
		t.Fatalf("got %v", rs)
	}
	for i := range want {
		if rs[i] != want[i] {
			t.Errorf("root %d: got %v want %v", i, rs[i], want[i])
		}
	}
}

func TestRootsForLinuxUnchanged(t *testing.T) {
	home := filepath.Join(string(filepath.Separator), "u", "alice")
	rs := rootsFor("linux", home, "")
	if len(rs) != 6 || rs[0].Path != filepath.Join(home, ".mozilla", "firefox") || rs[4] != (Root{filepath.Join(home, ".waterfox"), Waterfox}) {
		t.Fatalf("linux roots changed: %v", rs)
	}
}

// A profiles.ini written by Firefox on Windows: backslash separators, IsRelative=1, and an install section.
func TestReadRootWindowsStyleProfilesIni(t *testing.T) {
	root := t.TempDir()
	ini := "[Install308046B0AF4A39CB]\r\nDefault=Profiles/aaaa1111.default-release\r\nLocked=1\r\n\r\n" +
		"[Profile1]\r\nName=default\r\nIsRelative=1\r\nPath=Profiles/bbbb2222.default\r\n\r\n" +
		"[Profile0]\r\nName=default-release\r\nIsRelative=1\r\nPath=Profiles\\aaaa1111.default-release\r\nDefault=1\r\n\r\n" +
		"[Profile2]\r\nName=Work\r\nIsRelative=1\r\nPath=Profiles\\cccc3333.Work\r\n\r\n" +
		"[General]\r\nStartWithLastProfile=1\r\nVersion=2\r\n"
	if err := os.WriteFile(filepath.Join(root, "profiles.ini"), []byte(ini), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"aaaa1111.default-release", "bbbb2222.default", "cccc3333.Work"} {
		if err := os.MkdirAll(filepath.Join(root, "Profiles", d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ps := readRoot(Root{Path: root, Family: Firefox})
	byName := map[string]Profile{}
	for _, p := range ps {
		byName[p.Name] = p
	}
	w, ok := byName["Work"]
	if !ok {
		t.Fatalf("Work not found in %v", ps)
	}
	if w.Path != filepath.Join(root, "Profiles", "cccc3333.Work") || !w.Exists {
		t.Fatalf("backslash relative path not resolved: %q exists=%v", w.Path, w.Exists)
	}
	if d := byName["default-release"]; d.Path != filepath.Join(root, "Profiles", "aaaa1111.default-release") || !d.Default {
		t.Fatalf("install default (slash path in [Install]) not matched to the backslash profile: %+v", d)
	}
}

func TestResolveWindowsAbsolutePathIsNotRelative(t *testing.T) {
	// On Windows an IsRelative=0 path like D:\Profiles\x is absolute; on Linux it is not, and must never escape
	// the root: it is joined below it instead of being treated as a rooted path.
	root := filepath.Join(string(filepath.Separator), "r")
	got := resolve(root, `Profiles\x`, true)
	if got != filepath.Join(root, "Profiles", "x") {
		t.Fatalf("got %q", got)
	}
}
