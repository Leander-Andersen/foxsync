package doctor

import (
	"os"
	"strconv"
	"strings"
	"time"

	"foxsync/internal/platform"
	"foxsync/internal/state"
)

// Proc is a running foxsync program of this user. Unsure: it could not be looked at closely, so nothing is known about
// whose it is or when it started.
type Proc struct {
	PID     int
	Image   string
	Started time.Time
	Unsure  bool
}

func isFoxsyncImage(name string) bool {
	n := strings.ToLower(name[strings.LastIndexAny(name, `\/`)+1:])
	return (strings.HasPrefix(n, "foxsync.exe") || strings.HasPrefix(n, "foxsyncw.exe"))
}

// windowsDaemon says whether the background sync runs. The tray and the app are the same program, so a process list
// alone cannot tell; the background sync writes its process id to daemon.pid once it holds the lock.
//   - that process is there and started before the file was written: it runs;
//   - no other foxsync runs at all, or every other one started before the file was written (so none can be a background
//     sync that took over from the recorded one): it does not run;
//   - anything else (a background sync too old to write the file, a process list that cannot be read): unknown.
func windowsDaemon(st *state.State, list func() ([]Proc, error), self int) platform.LockState {
	procs, err := list()
	if err != nil {
		return platform.LockUnknown
	}
	pid, at := 0, time.Time{}
	file := st.DataPath("daemon.pid")
	if fi, err := os.Stat(file); err == nil {
		if b, err := os.ReadFile(file); err == nil {
			if n, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
				pid, at = n, fi.ModTime()
			}
		}
	}
	var others []Proc
	for _, p := range procs {
		if p.PID == self || !isFoxsyncImage(p.Image) {
			continue
		}
		if p.PID == pid && !p.Unsure && !p.Started.After(at.Add(2*time.Second)) {
			return platform.LockHeld
		}
		others = append(others, p)
	}
	for _, p := range others {
		if pid == 0 || p.Unsure || !p.Started.Before(at) {
			return platform.LockUnknown
		}
	}
	return platform.LockFree
}
