package doctor

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"foxsync/internal/platform"
	"foxsync/internal/release"
	"foxsync/internal/state"
	"foxsync/internal/textsafe"
)

// findOnPath lists the distinct foxsync programs on PATH. Each is asked its version with `foxsync version`, which
// reads no state and writes nothing.
func findOnPath(goos string) []Binary {
	name := "foxsync"
	if goos == "windows" {
		name = "foxsync.exe"
	}
	var out []Binary
	seen := map[string]bool{}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			continue
		}
		p := filepath.Join(dir, name)
		fi, err := os.Stat(p)
		if err != nil || !fi.Mode().IsRegular() || (goos != "windows" && fi.Mode().Perm()&0o111 == 0) {
			continue
		}
		real, err := filepath.EvalSymlinks(p)
		if err != nil {
			real = p
		}
		if seen[real] {
			continue
		}
		seen[real] = true
		out = append(out, Binary{Path: p, Real: real, Version: askVersion(real)})
	}
	return out
}

var versionRE = regexp.MustCompile(`[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?`)

// askVersion runs `<exe> version` with a short limit.
func askVersion(exe string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "version")
	platform.NoWindow(cmd)
	b, err := cmd.Output()
	if err != nil {
		return ""
	}
	return versionRE.FindString(string(b))
}

func sameFile(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	if err1 != nil || err2 != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	if ra == rb {
		return true
	}
	fa, e1 := os.Stat(ra)
	fb, e2 := os.Stat(rb)
	return e1 == nil && e2 == nil && os.SameFile(fa, fb)
}

// What is known about the background sync.
const (
	bgUnknown = iota
	bgRunning
	bgStopped
)

// checkInstall: group A, everything that needs no server. cfg is nil when the settings file cannot be read.
func (r *run) checkInstall(cfg *state.Config) {
	e := r.env

	// install.binary_path: one foxsync, and it is the one a user types
	bins := e.PathBinaries()
	switch {
	case len(bins) == 0:
		r.warn("install.binary_path", GInstall, "", "foxsync is not on your PATH, so typing \"foxsync\" in a terminal will not find it.",
			"Add the folder of "+e.Exe+" to your PATH, or run the installer again.")
	case len(bins) == 1:
		if sameFile(bins[0].Real, e.Exe) {
			r.pass("install.binary_path", GInstall, "", "foxsync is installed once ("+e.Exe+", version "+e.Version+").")
		} else {
			r.warn("install.binary_path", GInstall, "", "Typing \"foxsync\" runs "+bins[0].Path+", not the copy running this check ("+e.Exe+").",
				"Keep one copy: remove the one you do not use, or run the installer again.")
		}
	default:
		differ := false
		known := ""
		var parts []string
		for _, b := range bins {
			v := b.Version
			if v == "" {
				v = "unknown version"
			} else if known == "" {
				known = v
			} else if v != known {
				differ = true
			}
			parts = append(parts, b.Path+" ("+v+")")
		}
		msg := "There are " + strconv.Itoa(len(bins)) + " copies of foxsync on your PATH: " + strings.Join(parts, "; ") + "."
		fix := "Keep one copy and remove the others, then restart the background sync (or log out and in)."
		if differ {
			r.fail("install.binary_path", GInstall, "", msg+" They are different versions, so the background sync may be running an old one.", fix)
		} else {
			r.warn("install.binary_path", GInstall, "", msg, fix)
		}
	}

	r.checkBackgroundProgram()
	r.checkAddresses(cfg)

	if cfg == nil {
		why := "foxsync's settings file cannot be read."
		for _, id := range []string{"install.background_sync", "install.autostart"} {
			r.unchecked(id, GInstall, "", why)
		}
		r.checkTooOld("")
		return
	}
	enrolled := cfg.Server != "" && cfg.DeviceID != ""

	r.checkRunning("install.background_sync", "daemon.lock", "The background sync", enrolled)
	running := r.checkRunningProgram()

	// install.tray: optional and information only, so never worse than a pass
	switch e.ProbeLock("tray.lock") {
	case platform.LockHeld:
		r.pass("install.tray", GInstall, "", "The status icon (tray) is running.")
	case platform.LockFree:
		r.pass("install.tray", GInstall, "", "The status icon (tray) is not running. It is optional; syncing does not need it.")
	default:
		r.pass("install.tray", GInstall, "", "Whether the status icon (tray) runs cannot be told from here. It is optional; syncing does not need it.")
	}

	// install.autostart
	on, off := e.Autostart()
	switch {
	case on != "":
		r.pass("install.autostart", GInstall, "", "The background sync starts by itself when you log in ("+autostartWords(on, e.GOOS)+").")
	case !enrolled:
		r.pass("install.autostart", GInstall, "", "Not needed yet: this computer is not set up.")
	case e.OptedOut():
		r.pass("install.autostart", GInstall, "", "You removed the automatic start of the background sync on purpose; start it yourself when you want to sync.")
	case off != "":
		r.warn("install.autostart", GInstall, "", "The background sync will not start when you log in: "+off+".", "Run: foxsync install-service")
	default:
		r.warn("install.autostart", GInstall, "", "Nothing starts the background sync when you log in, so syncing stops after a restart.",
			"Run: foxsync install-service")
	}

	if running == "" && e.GOOS == "windows" && r.bg == bgRunning {
		running = startedVersion(e.St) // the program cannot be asked here; its own log says what it is
	}
	r.checkTooOld(running)
}

// checkBackgroundProgram: on Windows the logon task, the tray and the Start menu start the window-less program next to
// foxsync.exe. An antivirus program that removes it usually leaves foxsync.exe, which then has to say so.
func (r *run) checkBackgroundProgram() {
	const id = "install.background_program"
	e := r.env
	if e.GOOS != "windows" || !strings.EqualFold(filepath.Base(platform.ConsoleExeFor(e.Exe)), "foxsync.exe") {
		return
	}
	p := platform.GUIPath(e.Exe)
	switch _, err := os.Stat(p); {
	case err == nil:
		r.pass(id, GInstall, "", "The program that runs in the background ("+platform.GUIName+") is there.")
	case errors.Is(err, os.ErrNotExist):
		r.fail(id, GInstall, "", "The program that runs in the background is missing ("+p+"). An antivirus program may have removed it.",
			"Look at the protection history of your antivirus program. To put it back: run foxsync update, then foxsync install-service and foxsync install-desktop (if it stays missing, run the installer again).")
	default:
		r.unchecked(id, GInstall, "", "the program that runs in the background cannot be looked at ("+short(err)+").")
	}
}

// startedVersion is the version in the background sync's newest "daemon started" line.
func startedVersion(st *state.State) (v string) {
	lines, _, _ := readLog(st)
	for _, l := range lines {
		if l.msg == "daemon started" {
			v = l.version
		}
	}
	return v
}

// checkRunningProgram compares the program the background sync runs with this one (only where the system says who holds
// the lock). It returns that program's version, "" when it is not known.
func (r *run) checkRunningProgram() string {
	const id = "install.running_program"
	e := r.env
	if r.bg != bgRunning || e.GOOS == "windows" { // doctor.ps1 compares the programs on Windows
		return ""
	}
	exe, ok := e.LockHolder("daemon.lock")
	if !ok {
		r.unchecked(id, GInstall, "", "which program the background sync runs cannot be read.")
		return ""
	}
	if p, gone := strings.CutSuffix(exe, " (deleted)"); gone {
		r.warn(id, GInstall, "", "The background sync still runs a program file that was replaced or removed since it started ("+p+").", "Log out and in, so that it starts again.")
		return ""
	}
	if sameFile(exe, e.Exe) {
		r.pass(id, GInstall, "", "The background sync runs the same program as this check.")
		return e.Version
	}
	v := e.VersionOf(exe)
	fix := "Keep one copy of foxsync, then log out and in."
	switch {
	case v == "":
		r.warn(id, GInstall, "", "The background sync runs another program ("+exe+") than this check ("+e.Exe+"), and its version cannot be told.", fix)
	case v != e.Version:
		r.fail(id, GInstall, "", "The background sync runs version "+v+" ("+exe+"), not this version "+e.Version+" ("+e.Exe+").", fix)
	default:
		r.warn(id, GInstall, "", "The background sync runs another copy of this version ("+exe+").", fix)
	}
	return v
}

// checkTooOld: the server refuses uploads from a version (a note the background sync keeps), whichever version wrote it.
func (r *run) checkTooOld(running string) {
	const id = "install.too_old"
	e := r.env
	n, err := e.St.RawQuotaNote()
	if err != nil {
		r.unchecked(id, GInstall, "", "the note about refused uploads cannot be read ("+short(err)+").")
		return
	}
	recent := n != nil && e.Now().Sub(time.UnixMilli(n.At)) <= 25*time.Hour
	switch {
	case n != nil && n.Quota == "agent_too_old" && running != "" && n.AgentVersion != running:
		r.pass(id, GInstall, "", "The refused version ("+textsafe.Clean(n.AgentVersion)+") is no longer the one that runs.")
	case n != nil && n.Quota == "agent_too_old" && (running != "" && n.AgentVersion == running || recent && n.AgentVersion == e.Version):
		r.fail(id, GInstall, "", "The server no longer accepts changes from this version of foxsync ("+textsafe.Clean(n.AgentVersion)+"), so nothing is being uploaded.",
			"Run: foxsync update")
	case n != nil && n.Quota == "agent_too_old" && recent:
		r.warn(id, GInstall, "", "A foxsync of version "+textsafe.Clean(n.AgentVersion)+" on this computer was refused as too old "+ago(e.Now().Sub(time.UnixMilli(n.At)))+" ago; this check is version "+e.Version+".",
			"Make sure the background sync runs the new version: log out and in.")
	default:
		r.pass(id, GInstall, "", "No refusal of this version is recorded.")
	}
}

func autostartWords(method, goos string) string {
	switch method {
	case "task":
		return "a scheduled task"
	case "systemd":
		return "a user service"
	case "cron":
		return "a scheduled job"
	case "autostart", "startup":
		return "a startup entry"
	}
	return method
}

// checkRunning looks at a single-instance lock without taking it.
func (r *run) checkRunning(id, lock, what string, enrolled bool) {
	e := r.env
	state := e.ProbeLock(lock)
	if state != platform.LockHeld && enrolled && !e.St.UserPaused() && e.OptedOut() {
		if state == platform.LockFree {
			r.bg = bgStopped
		}
		r.pass(id, GInstall, "", "You removed the background sync on purpose, so foxsync syncs only when you run it (foxsync sync). To turn it back on: foxsync install-service")
		return
	}
	switch state {
	case platform.LockHeld:
		r.bg = bgRunning
		// Windows: removing the task does not end what it started (an older uninstall-service left it running)
		if on, off := e.Autostart(); id == "install.background_sync" && e.GOOS == "windows" && on == "" && off == "" {
			who := ""
			if b, err := os.ReadFile(filepath.Join(e.St.Env.DataDir, "daemon.pid")); err == nil {
				if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && pid > 0 {
					who = " (process " + strconv.Itoa(pid) + ")"
				}
			}
			r.warn(id, GInstall, "", what+" is running"+who+" although no service is installed that starts it.",
				"To stop it: foxsync uninstall-service. To have it start when you sign in: foxsync install-service")
			return
		}
		r.pass(id, GInstall, "", what+" is running.")
	case platform.LockFree:
		r.bg = bgStopped
		if !enrolled {
			r.pass(id, GInstall, "", what+" is not running, which is right: this computer is not set up yet.")
			return
		}
		if e.St.UserPaused() {
			r.pass(id, GInstall, "", what+" is not running because you paused syncing.")
			return
		}
		// only a user service or a task is started by install-service; the app starts the others
		fix := "Open the foxsync app (or run: foxsync ui); it starts the background sync."
		if on, off := e.Autostart(); on == "systemd" || on == "task" || on == "" && off != "" {
			fix = "Run: foxsync install-service (it starts the background sync again)."
		}
		r.fail(id, GInstall, "", what+" is not running, so nothing syncs by itself.", fix)
	default:
		// this system cannot say without taking the lock, which could stop a program that is starting
		if !enrolled {
			r.pass(id, GInstall, "", what+" is not needed yet: this computer is not set up.")
			return
		}
		msg := "Whether " + what + " runs cannot be told from here, and no sync has finished yet."
		if t := e.St.Time("sync", "device"); t > 0 {
			msg = what + " synced " + ago(e.Now().Sub(time.UnixMilli(t))) + " ago; whether it runs now cannot be told from here."
		}
		r.add(Result{ID: id, Group: GInstall, Status: Warn, Unchecked: true, Message: msg,
			Fix: "Look in Task Manager for foxsync, or run the doctor.ps1 script, which checks this."})
	}
}

// checkVersion: group A, the running version against what the server wants (needs the server).
func (r *run) checkVersion(s *session) {
	const id = "install.version"
	if s == nil || s.unauth == nil {
		why := r.why
		if why == "" {
			why = "the server could not be reached."
		}
		r.unchecked(id, GInstall, "", why)
		return
	}
	a, err := s.assessment(r.env)
	if s.updateAnswer(err) == updNone {
		r.pass(id, GInstall, "", "The server has not published a version to compare with.")
		return
	}
	if err != nil {
		r.unchecked(id, GInstall, "", "the server's update information could not be read ("+short(err)+").")
		return
	}
	switch a.Action {
	case release.ActUpToDate:
		r.pass(id, GInstall, "", "This computer runs the version the server wants ("+a.Target+").")
	case release.ActStayOlder:
		r.pass(id, GInstall, "", "This computer runs "+a.Current+", which is newer than the server's "+a.Target+"; it stays as it is.")
	case release.ActUpdate:
		r.warn(id, GInstall, "", "This computer runs "+a.Current+", the server wants "+a.Target+".", "Run: foxsync update (the background sync also does it by itself when automatic updates are on).")
	case release.ActRollback:
		r.warn(id, GInstall, "", "The server asks this computer to go back to "+a.Target+" (it runs "+a.Current+").", "Run: foxsync update")
	default:
		r.warn(id, GInstall, "", "The server's wanted version ("+a.Target+") is below the oldest this program accepts, so it was not used.", "Ask the administrator.")
	}
}
