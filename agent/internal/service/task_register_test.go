package service

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"foxsync/internal/paths"
)

// A failed schtasks /Create must leave no marker: otherwise the agent believes a task exists, never registers it, and
// the background sync never starts at logon.
func TestFailedTaskRegistrationLeavesNoMarker(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FOXSYNC_HOME", "") // a "real system": the (fake) Task Scheduler is called
	env := paths.Env{Home: home, DataDir: filepath.Join(home, "data")}
	old, wait := schtasks, startWait
	defer func() { schtasks, startWait = old, wait }()
	startWait = 0 // nothing ever starts here

	var xmlArg string
	schtasks = func(args ...string) ([]byte, error) {
		for i, a := range args {
			if a == "/XML" {
				xmlArg = args[i+1]
				b, err := os.ReadFile(xmlArg)
				if err != nil || len(b) < 2 || b[0] != 0xFF || b[1] != 0xFE {
					t.Errorf("schtasks must get a readable UTF-16 file: %v", err)
				}
			}
		}
		return []byte("ERROR: Access is denied."), errors.New("exit status 1")
	}
	exe := filepath.Join(home, "foxsync.exe")
	if _, err := Install(env, exe, Options{Method: Task}); err == nil {
		t.Fatal("a failed registration must be an error")
	}
	if InstalledMethod(env) == Task {
		t.Fatal("marker written although the task does not exist")
	}
	if xmlArg == "" {
		t.Fatal("schtasks was not called with /XML")
	}
	if _, err := os.Stat(xmlArg); err == nil {
		t.Fatal("temporary definition left behind")
	}

	// the registration works: the marker appears, and only then
	schtasks = func(args ...string) ([]byte, error) {
		if args[0] == "/Create" && InstalledMethod(env) == Task {
			t.Error("marker must be written after schtasks succeeded, not before")
		}
		return nil, nil
	}
	if _, err := Install(env, exe, Options{Method: Task}); err != nil {
		t.Fatal(err)
	}
	if InstalledMethod(env) != Task {
		t.Fatal("marker missing after a successful registration")
	}
}
