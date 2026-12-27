package desktop

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"foxsync/internal/paths"
)

func testEnv(t *testing.T) paths.Env {
	t.Helper()
	t.Setenv("FOXSYNC_HOME", t.TempDir())
	env, err := paths.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	return env
}

// linuxOnly skips a test of the freedesktop entries and PNG tray icons; Windows starts the tray from the Run key.
func linuxOnly(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("freedesktop entries and PNG tray icons are Linux only")
	}
}

func TestInstallAndRemove(t *testing.T) {
	linuxOnly(t)
	env := testEnv(t)
	exe := "/home/u/.local/bin/foxsync"
	done, err := Install(env, exe, false)
	if err != nil {
		t.Fatal(err)
	}
	app := filepath.Join(env.Home, ".local/share/applications/foxsync.desktop")
	tray := filepath.Join(env.Home, ".config/autostart/foxsync-tray.desktop")
	svg := filepath.Join(env.Home, ".local/share/icons/hicolor/scalable/apps/foxsync.svg")
	for _, p := range []string{app, tray, svg, filepath.Join(env.Home, ".local/share/applications/foxsync-link.desktop"), filepath.Join(env.Home, ".local/share/icons/hicolor/48x48/apps/foxsync.png")} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("missing %s", p)
		}
	}
	if len(done) != 7 { // the foxsync:// link has its own entry
		t.Errorf("wrote %d files, want 7", len(done))
	}
	b, _ := os.ReadFile(app)
	if !strings.Contains(string(b), `Exec="`+exe+`" gui`) || !strings.Contains(string(b), "Icon=foxsync") {
		t.Errorf("app entry:\n%s", b)
	}
	b, _ = os.ReadFile(tray)
	if !strings.Contains(string(b), `Exec="`+exe+`" tray`) {
		t.Errorf("tray entry:\n%s", b)
	}
	// idempotent
	if _, err := Install(env, exe, false); err != nil {
		t.Fatal(err)
	}
	// an unrelated file next to ours survives Remove
	other := filepath.Join(env.Home, ".config/autostart/foxsync.desktop")
	if err := os.WriteFile(other, []byte("daemon"), 0o644); err != nil {
		t.Fatal(err)
	}
	gone, err := Remove(env, false)
	if err != nil || len(gone) != 7 {
		t.Fatalf("remove: %v %v", gone, err)
	}
	if _, err := os.Stat(app); err == nil {
		t.Error("app entry still there")
	}
	if _, err := os.Stat(other); err != nil {
		t.Error("Remove deleted the daemon autostart entry")
	}
	if g, _ := Remove(env, false); len(g) != 0 {
		t.Errorf("second remove removed %v", g)
	}
}

func TestDryRunWritesNothing(t *testing.T) {
	env := testEnv(t)
	exe := "/bin/foxsync"
	if runtime.GOOS == "windows" {
		exe = `C:\foxsync\foxsync.exe`
	}
	done, err := Install(env, exe, true)
	if err != nil || len(done) == 0 {
		t.Fatal(done, err)
	}
	if _, err := os.Stat(filepath.Join(env.Home, ".local")); err == nil {
		t.Error("dry run created files")
	}
}

func TestExeQuoting(t *testing.T) {
	if got := execQuote(`/a b/"x"$y%z`); got != `"/a b/\"x\"\$y%%z"` {
		t.Errorf("got %s", got)
	}
	if _, err := Install(testEnv(t), "relative/foxsync", true); err == nil {
		t.Error("relative exe accepted")
	}
}

func TestTrayIcons(t *testing.T) {
	for _, k := range []string{"ok", "syncing", "attention", "paused", "setup"} {
		if runtime.GOOS == "windows" { // the Windows tray only takes .ico
			if b := TrayIcon(k); len(b) < 100 || string(b[:6]) != "\x00\x00\x01\x00\x01\x00" {
				t.Errorf("icon %s is not an ICO", k)
			}
			continue
		}
		if b := TrayIcon(k); len(b) < 100 || string(b[1:4]) != "PNG" {
			t.Errorf("icon %s is not a PNG", k)
		}
	}
}
