package paths

import (
	"path/filepath"
	"testing"
)

func TestBaseDirsWindows(t *testing.T) {
	base := t.TempDir() // absolute on every OS (a bare "/x" is not absolute on Windows)
	env := map[string]string{}
	get := func(k string) string { return env[k] }
	home := filepath.Join(base, "u", "alice")

	cfg, data := baseDirs("windows", home, false, get)
	if cfg != filepath.Join(home, "AppData", "Roaming") || data != filepath.Join(home, "AppData", "Local") {
		t.Fatalf("fallback: %s %s", cfg, data)
	}
	appdata := filepath.Join(base, "x", "Roaming")
	local := filepath.Join(base, "x", "Local")
	env["APPDATA"], env["LOCALAPPDATA"] = appdata, local
	cfg, data = baseDirs("windows", home, false, get)
	if cfg != appdata || data != local {
		t.Fatalf("env: %s %s", cfg, data)
	}
	cfg, data = baseDirs("windows", home, true, get) // FOXSYNC_HOME: never the real folders
	if cfg == appdata || data == local {
		t.Fatalf("override ignored: %s %s", cfg, data)
	}
}

func TestBaseDirsLinuxUnchanged(t *testing.T) {
	base := t.TempDir() // absolute on every OS (a bare "/x" is not absolute on Windows)
	env := map[string]string{}
	get := func(k string) string { return env[k] }
	home := filepath.Join(base, "u", "alice")
	cfg, data := baseDirs("linux", home, false, get)
	if cfg != filepath.Join(home, ".config") || data != filepath.Join(home, ".local", "share") {
		t.Fatalf("%s %s", cfg, data)
	}
	env["XDG_CONFIG_HOME"] = filepath.Join(base, "c")
	if cfg, _ = baseDirs("linux", home, false, get); cfg != env["XDG_CONFIG_HOME"] {
		t.Fatal(cfg)
	}
	if cfg, _ = baseDirs("linux", home, true, get); cfg != filepath.Join(home, ".config") {
		t.Fatal(cfg)
	}
}
