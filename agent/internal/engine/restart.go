package engine

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"foxsync/internal/fsutil"
	"foxsync/internal/launch"
	"foxsync/internal/platform"
	"foxsync/internal/prefs"
	"foxsync/internal/state"
)

// Restarting a browser so that it takes a change now (a resolved conflict, a look, a pulled version) instead of when the
// owner closes it (DESIGN section 46). foxsync never writes into a profile while its browser runs, so the browser is
// asked to quit (SIGTERM, or WM_CLOSE on Windows: Firefox and Waterfox shut down cleanly on it and save the session), the change is synced in
// while it is closed, and the profile is opened again with its tabs restored once (the pref Firefox's own Restart
// uses). The process is only signalled after checking that it really holds files of that profile folder; a browser
// that does not close within the wait is left alone (never killed).

// RestartWait is how long Restart waits for the browser to close.
var RestartWait = 90 * time.Second

const resumeOncePref = "browser.sessionstore.resume_session_once"

// osRestartPref: Firefox on Windows sets it (with resumeOncePref) when Restart Manager closes it, as at logoff, and then
// restores the tabs only when Windows itself restarts it (-os-restarted). Started by foxsync it would only offer
// "Open previous tabs?", so it is removed.
const osRestartPref = "browser.sessionstore.resuming_after_os_restart"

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
		if platform.BrowserWindows(pid) > 1 {
			if err := waitSessionSave(ctx, m.Path, sessionSaveWait); err != nil {
				return res, err // cancelled while waiting: the browser stays open, untouched
			}
		}
		if err := platform.RequestCloseFile(pid, filepath.Join(m.Path, "parent.lock")); err != nil {
			return res, fmt.Errorf("could not ask the browser (pid %d) to close: %w", pid, err)
		}
		res.Closed = pid
		deadline := time.Now().Add(RestartWait)
		for {
			alive := platform.PidAlive(pid)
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
	_, osRestart := m[osRestartPref]
	if v, _ := m[resumeOncePref].(bool); v && !osRestart {
		return nil
	}
	m[resumeOncePref] = true
	delete(m, osRestartPref)
	mode := fs.FileMode(0o600)
	if fi, err := os.Stat(pp); err == nil {
		mode = fi.Mode().Perm()
	}
	return fsutil.WriteFileAtomic(pp, prefs.Serialise(m), mode)
}

// sessionSaveWait is a little over Firefox's periodic session save (browser.sessionstore.interval, 15 s).
var sessionSaveWait = 16 * time.Second

// waitSessionSave waits one full periodic session save of the browser before it is closed through Restart Manager (a
// browser with several windows on Windows). Firefox then quits with its session as of a periodic save, and a window
// opened a few seconds before was missing after the restart in most runs, even when a save had happened in between;
// waiting one whole interval kept every window in every run (Windows 11, Firefox 162, windows 2 s to 25 s old). A
// profile without Firefox's session file (Chromium) does not wait.
// It returns ctx.Err() when the restart was cancelled.
func waitSessionSave(ctx context.Context, dir string, d time.Duration) error {
	if _, err := os.Stat(filepath.Join(dir, "sessionstore-backups", "recovery.jsonlz4")); err != nil {
		return ctx.Err()
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}
