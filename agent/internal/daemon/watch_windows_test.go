//go:build windows

package daemon

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func waitWake(t *testing.T, wake <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-wake:
	case <-time.After(5 * time.Second):
		t.Fatalf("no wake-up after %s", what)
	}
}

func drain(wake <-chan struct{}) {
	for {
		select {
		case <-wake:
		case <-time.After(300 * time.Millisecond):
			return
		}
	}
}

// A profile folder that is deleted and made again (a restore, a user who moved it away and back) is watched again on
// the next Watch, without restarting the daemon.
func TestWatcherSurvivesFolderRecreated(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "abc.default")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	wake := make(chan struct{}, 1)
	w := newWatcher(wake)
	defer w.Close()
	w.Watch([]string{dir})
	time.Sleep(200 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(dir, "parent.lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitWake(t, wake, "parent.lock created")
	drain(wake)
	if err := os.WriteFile(filepath.Join(dir, "other.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-wake:
		t.Fatal("woke for a file that is not watched")
	case <-time.After(500 * time.Millisecond):
	}

	if err := os.RemoveAll(dir); err != nil {
		t.Fatalf("the watched folder cannot be deleted: %v", err)
	}
	// the loop must end (not spin) once the folder is gone
	deadline := time.Now().Add(5 * time.Second)
	for {
		w.mu.Lock()
		_, still := w.dirs[dir]
		w.mu.Unlock()
		if !still {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the loop of a deleted folder did not end")
		}
		time.Sleep(50 * time.Millisecond)
	}
	drain(wake)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatalf("the folder cannot be made again: %v", err)
	}
	w.Watch([]string{dir})
	time.Sleep(200 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(dir, "parent.lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitWake(t, wake, "parent.lock created in the folder made again")
}
