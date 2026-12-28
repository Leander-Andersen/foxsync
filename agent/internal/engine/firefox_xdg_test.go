package engine

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"foxsync/internal/discover"
	"foxsync/internal/paths"
	"foxsync/internal/state"
)

// A new profile goes where Firefox really reads: not into the newer folder while the old one exists, however fresh
// that one's profiles.ini is.
func TestPickRootFollowsFirefox(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux paths")
	}
	t.Setenv("FOXSYNC_HOME", t.TempDir())
	for _, base := range [][]string{{}, {".var", "app", "org.mozilla.firefox"}} {
		home := t.TempDir()
		at := func(p ...string) string {
			return filepath.Join(append(append([]string{home}, base...), p...)...)
		}
		old, xdg := at(".mozilla", "firefox"), at("config", "mozilla", "firefox")
		if len(base) == 0 {
			xdg = at(".config", "mozilla", "firefox")
		}
		mk := func(root string, age time.Duration) {
			t.Helper()
			ini := filepath.Join(root, "profiles.ini")
			if err := os.MkdirAll(root, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(ini, []byte("[General]\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(ini, time.Now().Add(-age), time.Now().Add(-age)); err != nil {
				t.Fatal(err)
			}
		}
		e := &Engine{St: &state.State{Env: paths.Env{Home: home}}, Cfg: &state.Config{}}
		mk(xdg, 0)
		if got, err := e.PickRoot(discover.Firefox, ""); err != nil || got != xdg {
			t.Fatalf("only the new folder: %q %v", got, err)
		}
		mk(old, time.Hour)
		if got, err := e.PickRoot(discover.Firefox, ""); err != nil || got != old {
			t.Fatalf("both: %q %v, want %q", got, err, old)
		}
		if got := e.ProfileRoots(discover.Firefox); len(got) != 1 || got[0] != old {
			t.Fatalf("offered: %v", got)
		}
	}
}
