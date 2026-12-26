package launch

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWindowsInstallDirsAndLookup(t *testing.T) {
	pf := t.TempDir()
	local := t.TempDir()
	env := map[string]string{"ProgramFiles": pf, "LOCALAPPDATA": local}
	get := func(k string) string { return env[k] }

	dirs := windowsInstallDirs("waterfox", get)
	if len(dirs) == 0 || dirs[0] != filepath.Join(pf, "Waterfox") {
		t.Fatalf("dirs: %v", dirs)
	}
	if got := firstExisting(dirs, windowsExeNames["waterfox"]); got != "" {
		t.Fatalf("nothing installed yet, got %q", got)
	}
	// a per-user install under %LOCALAPPDATA%\Programs
	d := filepath.Join(local, "Programs", "Waterfox")
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(d, "waterfox.exe")
	if err := os.WriteFile(exe, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := firstExisting(dirs, windowsExeNames["waterfox"]); got != exe {
		t.Fatalf("got %q want %q", got, exe)
	}
	if ff := windowsInstallDirs("firefox", get); ff[0] != filepath.Join(pf, "Mozilla Firefox") {
		t.Fatalf("firefox dirs: %v", ff)
	}
}

func TestFindPlatformIsEmptyOffWindows(t *testing.T) {
	if os.PathSeparator == '/' && findPlatform("firefox") != "" {
		t.Fatal("Linux lookup must be unchanged")
	}
}
