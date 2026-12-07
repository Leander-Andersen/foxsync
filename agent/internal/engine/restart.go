package engine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"foxsync/internal/fsutil"
	"foxsync/internal/launch"
	"foxsync/internal/prefs"
	"foxsync/internal/state"
)

// Restarting a browser so that it takes a change now (a resolved conflict, a look, a pulled version) instead of when the
// owner closes it (DESIGN section 46). foxsync never writes into a profile while its browser runs, so the browser is
// asked to quit (SIGTERM: Firefox and Waterfox shut down cleanly on it and save the session), the change is synced in
// while it is closed, and the profile is opened again with its tabs restored once (the pref Firefox's own Restart
// uses). The process is only signalled after checking that it really holds files of that profile folder; a browser
// that does not close within the wait is left alone (never killed).

// RestartWait is how long Restart waits for the browser to close.
var RestartWait = 90 * time.Second

const resumeOncePref = "browser.sessionstore.resume_session_once"

type RestartResult struct {
	Profile  string `json:"profile"`   // local name
	Closed   int    `json:"closed"`    // pid that was asked to quit (0 = it was not running)
	PID      int    `json:"pid"`       // the browser started again
	SyncNote string `json:"sync_note"` // a sync problem while it was closed (the browser is opened anyway)
}

// RestartProfile closes the browser of the local profile m (when it runs), syncs it and opens it again.
func (e *Engine) RestartProfile(ctx context.Context, m state.Mapping, extra []string) (*RestartResult, error) {
	res := &RestartResult{Profile: e.localName(m)}
	br, err := launch.Find(m.Family, e.Cfg.Browsers)
	if err != nil {
		return res, err
	}
	if br.Kind == "flatpak" || br.Kind == "snap" {
		if in, _ := inUse(m.Path); in {
			return res, fmt.Errorf("%s runs sandboxed (%s): close it yourself, foxsync applies the change and you can open it again", familyLabel(m.Family), br.Kind)
		}
	}
	if in, _ := inUse(m.Path); in {
		pid, err := browserPID(m.Path)
		if err != nil {
			return res, err
		}
		if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
			return res, fmt.Errorf("could not ask the browser (pid %d) to close: %w", pid, err)
		}
		res.Closed = pid
		deadline := time.Now().Add(RestartWait)
		for {
			alive := syscall.Kill(pid, 0) == nil
			in, _ := inUse(m.Path)
			if !alive && !in {
				break
			}
			if time.Now().After(deadline) {
				return res, fmt.Errorf("%s did not close within %s (maybe it is asking something, like whether to close several tabs); nothing else was changed", familyLabel(m.Family), RestartWait)
			}
			select {
			case <-ctx.Done():
				return res, ctx.Err()
			case <-time.After(300 * time.Millisecond):
			}
		}
		if err := setResumeOnce(m.Path); err != nil {
			e.warnf("%s: the tabs may not be restored: %v", res.Profile, err)
		}
	}
	or, err := e.OpenProfile(ctx, m.LogicalID, OpenOpts{Family: m.Family, Extra: extra})
	if or != nil {
		res.PID, res.SyncNote = or.PID, or.SyncNote
	}
	return res, err
}

// browserPID is the process holding the profile's lock, after checking it is a local process that has files of this
// profile folder open (so a recycled pid or a lock of another computer is never signalled).
func browserPID(dir string) (int, error) {
	target, err := os.Readlink(filepath.Join(dir, "lock"))
	if err != nil {
		return 0, errors.New("the browser's lock does not name a process; close the browser yourself")
	}
	i := strings.LastIndexByte(target, '+')
	pid, perr := strconv.Atoi(target[i+1:])
	if i < 0 || perr != nil || pid <= 1 {
		return 0, errors.New("the browser's lock does not name a process; close the browser yourself")
	}
	clean := filepath.Clean(dir) + string(filepath.Separator)
	fds, err := os.ReadDir(fmt.Sprintf("/proc/%d/fd", pid))
	if err != nil {
		return 0, fmt.Errorf("process %d of the lock cannot be checked (%v); close the browser yourself", pid, err)
	}
	for _, f := range fds {
		if t, err := os.Readlink(fmt.Sprintf("/proc/%d/fd/%s", pid, f.Name())); err == nil && strings.HasPrefix(t, clean) {
			return pid, nil
		}
	}
	return 0, fmt.Errorf("process %d does not have this profile open; close the browser yourself", pid)
}

// setResumeOnce makes the next start of a CLOSED profile restore its last session once.
func setResumeOnce(dir string) error {
	pp := filepath.Join(dir, "prefs.js")
	b, err := os.ReadFile(pp)
	if err != nil {
		return err
	}
	m, _, err := prefs.Parse(b)
	if err != nil {
		return err
	}
	if v, _ := m[resumeOncePref].(bool); v {
		return nil
	}
	m[resumeOncePref] = true
	mode := fs.FileMode(0o600)
	if fi, err := os.Stat(pp); err == nil {
		mode = fi.Mode().Perm()
	}
	return fsutil.WriteFileAtomic(pp, prefs.Serialise(m), mode)
}
