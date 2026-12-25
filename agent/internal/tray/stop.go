package tray

import (
	"errors"
	"os"
	"time"

	"foxsync/internal/fsutil"
	"foxsync/internal/state"
)

// The tray is asked to close through a file in the data folder, like the background sync (service/stop.go): Windows has
// no signal for it.
const stopFile = "tray.stop"

func stopRequested(st *state.State) bool {
	fi, err := os.Stat(st.DataPath(stopFile))
	return err == nil && time.Since(fi.ModTime()) < 2*time.Minute
}

// StopRunning asks the running tray to close and waits for it. It reports whether one was running.
func StopRunning(st *state.State, wait time.Duration) (bool, error) {
	free := func() bool {
		if _, err := os.Stat(st.DataPath("tray.lock")); err != nil {
			return errors.Is(err, os.ErrNotExist)
		}
		unlock, err := st.TryLock("tray.lock")
		if err != nil {
			return false
		}
		unlock()
		return true
	}
	if free() {
		return false, nil
	}
	if err := fsutil.WriteFileAtomic(st.DataPath(stopFile), []byte("foxsync asks the tray to close\n"), 0o600); err != nil {
		return true, err
	}
	defer os.Remove(st.DataPath(stopFile))
	for end := time.Now().Add(wait); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		if free() {
			return true, nil
		}
	}
	return true, errors.New("it does not answer")
}
