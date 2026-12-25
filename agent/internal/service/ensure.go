package service

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"foxsync/internal/fsutil"
	"foxsync/internal/paths"
	"foxsync/internal/platform"
	"foxsync/internal/state"
)

// What Ensure did (for logs and tests).
const (
	ActionRunning      = "running"        // the daemon already holds its lock: nothing to do
	ActionNotEnrolled  = "not enrolled"   // nothing to sync yet
	ActionPaused       = "paused"         // the owner paused this computer: respected
	ActionOptedOut     = "opted out"      // the owner removed the service on purpose
	ActionStartedUnit  = "started unit"   // systemctl --user start foxsync.service
	ActionInstalled    = "installed"      // no scheduler existed: installed the automatic one
	ActionStartedProc  = "started daemon" // a detached `foxsync daemon`
	detachedStartupLog = "daemon-start.log"
)

// OptOut says whether the owner removed the thing named by kind ("service" or "desktop") on purpose
// (`uninstall-service` / `uninstall-desktop`), so foxsync must not put it back by itself.
func OptOut(env paths.Env, kind string) bool {
	_, err := os.Lstat(filepath.Join(env.DataDir, kind+".optout"))
	return err == nil
}

// SetOptOut records (or clears) that opt-out. The marker holds no data.
func SetOptOut(env paths.Env, kind string, on bool) error {
	p := filepath.Join(env.DataDir, kind+".optout")
	if !on {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := fsutil.MkdirPrivate(env.DataDir); err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(p, []byte("the owner removed this on purpose; foxsync does not reinstall it by itself\n"), 0o600)
}

// InstalledMethod reports which scheduler entry exists ("" = none). The user crontab is only looked at on a real
// system (never under FOXSYNC_HOME).
func InstalledMethod(env paths.Env) string {
	switch {
	case fileExists(taskMarkerPath(env)):
		return Task
	case fileExists(unitPath(env)):
		return Systemd
	case fileExists(desktopPath(env)):
		return Autostart
	case realSystem() && cronUsable():
		if out, err := run("crontab", "-l"); err == nil && strings.Contains(string(out), cronBegin) {
			return Cron
		}
	}
	return ""
}

// RefreshUnit rewrites the systemd unit when the file on disk differs from what this program would write now
// (the program moved, or a newer foxsync changed the unit), then reloads systemd. It never restarts the daemon.
func RefreshUnit(env paths.Env, exe string) (bool, error) {
	p := unitPath(env)
	cur, err := os.ReadFile(p)
	if err != nil || string(cur) == UnitText(exe) {
		return false, nil
	}
	if err := checkExe(exe); err != nil {
		return false, err
	}
	if err := fsutil.WriteFileAtomic(p, []byte(UnitText(exe)), 0o644); err != nil {
		return false, err
	}
	if realSystem() {
		_, _ = run("systemctl", "--user", "daemon-reload")
	}
	return true, nil
}

// startUnit and startProcess are replaced in tests.
var (
	startUnit = func() error {
		out, err := run("systemctl", "--user", "start", "foxsync.service")
		return wrapOut(err, out)
	}
	startProcess = startDetached
)

func wrapOut(err error, out []byte) error {
	if err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// startDetached runs `exe daemon` in its own session with no terminal: it outlives the caller (a tray or a GUI
// server) and its own single-instance lock makes a second start harmless.
func startDetached(env paths.Env, exe string) error {
	cmd := exec.Command(exe, "daemon")
	cmd.Stdin, cmd.Stdout = nil, nil
	if lf, err := os.OpenFile(filepath.Join(env.DataDir, detachedStartupLog), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err == nil {
		cmd.Stderr = lf
		defer lf.Close()
	}
	platform.Detach(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// Ensure starts the background sync when it should be running and is not. It is what makes "foxsync starts
// background sync by itself" true: the tray calls it from its status poll, the local GUI server at start and when
// the first-run walkthrough finishes. The checks, in order:
//
//   - the daemon holds daemon.lock: nothing to do (idempotent; a duplicate start would only exit)
//   - this device is not enrolled, or the owner paused this computer: nothing to do
//   - a systemd unit is installed: refresh it if it differs, then `systemctl --user start` it
//   - a scheduled task is installed: run it, as it is: Ensure never registers, changes or deletes an installed task
//     (the program moved, the old shared name, another account took it): that is `foxsync install-service`
//   - no scheduler entry exists (and the owner did not remove it on purpose): install the automatic one (once; the
//     entry then exists), and start a detached daemon when that method does not start one itself
//   - otherwise (cron / autostart entry that cannot be started on demand, or FOXSYNC_HOME): start a detached daemon
//
// Under FOXSYNC_HOME (tests, simulated second computers) systemctl is never run. log gets one line per action.
func Ensure(st *state.State, exe string, log io.Writer) (string, error) {
	if log == nil {
		log = io.Discard
	}
	unlock, err := st.TryLock("daemon.lock")
	if err != nil {
		if errors.Is(err, state.ErrLocked) {
			return ActionRunning, nil
		}
		return "", err
	}
	unlock()
	cfg, err := st.LoadConfig()
	if err != nil {
		return "", err
	}
	if cfg.Server == "" || cfg.DeviceID == "" {
		return ActionNotEnrolled, nil
	}
	if st.UserPaused() {
		return ActionPaused, nil
	}
	if err := checkExe(exe); err != nil {
		return "", err
	}
	method := InstalledMethod(st.Env)
	// a task of this account without its marker (a cleared data folder) is installed too: never register over it
	if method == "" && !OptOut(st.Env, "service") && goos == "windows" && realSystem() {
		if _, err := QueryTask(); err == nil {
			method = Task
		}
	}
	switch method {
	case Systemd:
		if _, err := RefreshUnit(st.Env, exe); err != nil {
			fmt.Fprintf(log, "service: could not refresh the systemd unit: %v\n", err)
		}
		if realSystem() && systemdUsable() {
			if err := startUnit(); err == nil {
				fmt.Fprintln(log, "service: background sync was not running; started foxsync.service")
				return ActionStartedUnit, nil
			} else {
				fmt.Fprintf(log, "service: could not start foxsync.service (%v); starting the daemon directly\n", err)
			}
		}
	case Task:
		if realSystem() {
			if err := startTask(); err != nil {
				fmt.Fprintf(log, "service: could not start the scheduled task (%v); starting it directly\n", err)
			} else if waitRunning(st.Env) {
				fmt.Fprintln(log, "service: background sync was not running; started the scheduled task")
				return ActionStartedUnit, nil
			} else {
				fmt.Fprintln(log, "service: the scheduled task did not start the background sync; starting it directly")
			}
		}
	case "":
		if OptOut(st.Env, "service") {
			return ActionOptedOut, nil
		}
		r, err := Install(st.Env, exe, Options{})
		if err != nil {
			what := "the daemon"
			if goos == "windows" {
				what = "it"
			}
			fmt.Fprintf(log, "service: could not install the background service (%v); starting %s directly\n", err, what)
		} else {
			fmt.Fprintf(log, "service: background sync was not running and no service was installed; installed one (%s)\n", r.Method)
			if realSystem() && (r.Method == Systemd || r.Method == Task && waitRunning(st.Env)) {
				return ActionInstalled, nil // enable --now / the task run started it
			}
		}
	}
	if err := startProcess(st.Env, exe); err != nil {
		return "", fmt.Errorf("start the background sync: %w", err)
	}
	fmt.Fprintln(log, "service: background sync was not running; started it")
	return ActionStartedProc, nil
}
