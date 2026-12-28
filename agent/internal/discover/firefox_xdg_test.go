package discover

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

// A new Flatpak Firefox keeps its profiles under config/mozilla/firefox; an older install stays where it was.
func TestFlatpakFirefoxBothFolders(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux paths")
	}
	t.Setenv("FOXSYNC_HOME", t.TempDir())
	home := t.TempDir()
	app := filepath.Join(home, ".var", "app", "org.mozilla.firefox")
	old, xdg := filepath.Join(app, ".mozilla", "firefox"), filepath.Join(app, "config", "mozilla", "firefox")
	mk := func(root string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(root, "a.default"), 0o700); err != nil {
			t.Fatal(err)
		}
		ini := "[Profile0]\nName=default\nIsRelative=1\nPath=a.default\n"
		if err := os.WriteFile(filepath.Join(root, "profiles.ini"), []byte(ini), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	listed := func() (out []string) {
		ps, err := Discover(home, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range ps {
			out = append(out, p.Path)
		}
		return out
	}
	offered := func(root string) bool {
		return slices.ContainsFunc(NewProfileRoots(home, nil), func(r Root) bool { return r.Path == root })
	}
	mk(xdg)
	if got := listed(); !slices.Equal(got, []string{filepath.Join(xdg, "a.default")}) || !offered(xdg) {
		t.Fatalf("new location: listed %v, offered %v", got, offered(xdg))
	}
	mk(old)
	if got := listed(); len(got) != 2 || offered(xdg) || !offered(old) {
		t.Fatalf("both: listed %v, offers new %v old %v", got, offered(xdg), offered(old))
	}
	if err := os.RemoveAll(xdg); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(old, xdg); err != nil {
		t.Fatal(err)
	}
	if got := listed(); !slices.Equal(got, []string{filepath.Join(old, "a.default")}) {
		t.Fatalf("one a link to the other: listed %v", got)
	}
}
