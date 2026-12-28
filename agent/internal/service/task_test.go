package service

import (
	"os"
	"path/filepath"
	"testing"

	"foxsync/internal/paths"
)

func TestAnOldTaskUnderFoxsyncHomeNeverCallsSchtasks(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FOXSYNC_HOME", home)
	env := paths.Env{Home: home, DataDir: filepath.Join(home, "data")}
	called := false
	old := schtasks
	schtasks = func(...string) ([]byte, error) { called = true; return nil, nil }
	defer func() { schtasks = old }()

	if err := os.MkdirAll(env.DataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(taskMarkerPath(env), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if InstalledMethod(env) != Task {
		t.Fatal("marker not seen")
	}
	done, err := Uninstall(env, Options{})
	if called {
		t.Fatal("Task Scheduler was touched under FOXSYNC_HOME")
	}
	if err != nil || len(done) == 0 {
		t.Fatalf("uninstall: %v %v", done, err)
	}
	if _, err := os.Stat(taskMarkerPath(env)); err == nil {
		t.Fatal("marker left behind")
	}
}
