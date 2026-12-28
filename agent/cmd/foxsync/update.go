package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"runtime/debug"
	"strings"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/desktop"
	"foxsync/internal/engine"
	"foxsync/internal/health"
	"foxsync/internal/localui"
	"foxsync/internal/platform"
	"foxsync/internal/release"
	"foxsync/internal/service"
	"foxsync/internal/state"
)

// commit is set at release time (-X main.commit=<sha>); otherwise the VCS revision the Go toolchain
// stamped into the binary, if any.
var commit = ""

func commitID() string {
	if commit != "" {
		return commit
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, s := range bi.Settings {
			if s.Key == "vcs.revision" && len(s.Value) >= 7 {
				return s.Value[:12]
			}
		}
	}
	return "unknown"
}

func versionLine() string {
	return fmt.Sprintf("foxsync %s (commit %s)", version, commitID())
}

// exePath is the resolved path of this binary, taken at start: after a self-update the original
// path is replaced and /proc/self/exe would read "(deleted)".
func init() { localui.ExpectVersion = version; api.SetAgentVersion(version); desktop.Version = version }

// restoreChannel gives this process the channel the server last announced (stored with the target note), so its
// manifest fetch echoes it before the first device answer arrives (DESIGN section 49.7).
func restoreChannel(st *state.State) {
	if n := st.LoadTargetNote(); n != nil && state.ValidChannel(n.Channel) {
		api.SetSeenChannel(n.Channel, n.ChannelSource)
	}
}

var exePath = func() string {
	p, err := os.Executable()
	if err != nil {
		return ""
	}
	return p
}()

func updaterFor(st *state.State, server string) (*release.Updater, error) {
	if server == "" {
		cfg, err := st.LoadConfig()
		if err != nil {
			return nil, err
		}
		server = cfg.Server
	}
	if server == "" {
		return nil, errors.New("this computer is not connected; pass --server <origin>")
	}
	u := &release.Updater{Server: server, Current: version, Exe: exePath, Floor: st.UpdateFloor, RaiseFloor: st.RaiseUpdateFloor}
	u.Before = func(ctx context.Context) { learnChannel(ctx, st, server) }
	u.Observe = diagUpdateStep(st)
	return u, nil
}

// learnChannel asks the server one authenticated question so that the channel it announces for this computer (the
// server's, or the one an administrator set for the account) is known before the unauthenticated manifest fetch.
// Best effort: a computer that is offline or not enrolled just fetches the manifest without the header.
func learnChannel(ctx context.Context, st *state.State, server string) {
	cfg, err := st.LoadConfig()
	if err != nil || cfg.Server == "" || cfg.DeviceID == "" || cfg.Server != server {
		return
	}
	base, err := api.ParseServer(cfg.Server)
	if err != nil {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	_, _ = api.New(base, st.RefreshStore()).Me(cctx)
}

// rollbackAutoNote follows a local rollback while updates install automatically: computers follow the server's target
// (DESIGN section 49), so the background sync installs that version again at its next check, within a minute.
const rollbackAutoNote = "note: this computer installs updates automatically, so the background sync puts the server's version back within a minute; to stay on this version run: foxsync settings --device-auto-update never"

// autoInstallOn is the effective "install updates automatically" (server policy > this computer > account > on),
// read from the cached policy, for the status lines.
func autoInstallOn(st *state.State) bool {
	return st.EffectiveAutoUpdate(engine.TrustedPolicy(st).AutoUpdateEnabled()).On
}

// targetStatus is the plain-language state of this computer against the server's target.
func targetStatus(a *release.Assessment, autoOn bool) (code, text string) {
	switch a.Action {
	case release.ActUpToDate:
		return "up_to_date", "up to date"
	case release.ActUpdate, release.ActRollback:
		if a.Repair {
			if autoOn {
				return "updating", "repairing the install of " + a.Target
			}
			return "waiting", "waiting for you: run foxsync update to repair the install of " + a.Target
		}
		if autoOn {
			return "updating", "updating to " + a.Target
		}
		return "waiting", "waiting for you: run foxsync update to install " + a.Target
	case release.ActStayOlder:
		return "older", "server target is older: not downgrading"
	case release.ActRefused:
		return "refused", "refused: the server target is below the oldest version this computer accepts (" + a.Floor + ")"
	}
	return string(a.Action), string(a.Action)
}

// noteAssessment records the last look at the server's target (GUI, tray and status read it).
func noteAssessment(st *state.State, a *release.Assessment) {
	ch := api.SeenChannel()
	health.NoteWaiting(st, version, a.Action == release.ActUpdate)
	_ = st.SaveTargetNote(state.TargetNote{Target: a.Target, Rollback: a.Rollback, Action: string(a.Action), Floor: a.Floor, Locked: a.Locked, CheckedAt: time.Now().UnixMilli(), Channel: ch.Name, ChannelSource: ch.Source})
	if a.Action != release.ActUpdate {
		_ = st.SetPendingUpdate(nil)
	}
}

func cmdUpdate(ctx context.Context, st *state.State, args []string, out, errw io.Writer) (err error) {
	if platform.Starter(exePath) {
		return errStarter
	}
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	check := fs.Bool("check", false, "only report whether a newer release exists")
	allowDown := fs.Bool("allow-downgrade", false, "install the published release even if it is older than this one")
	rollback := fs.Bool("rollback", false, "put the previous binary (kept as foxsync.prev) back")
	server := fs.String("server", "", "server origin (default: the enrolled server)")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	u, err := updaterFor(st, *server)
	if err != nil {
		return err
	}
	if *rollback {
		p, err := u.Rollback()
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "rolled back: %s is the previous version again\n", p)
		restartNote(st, out)
		if autoInstallOn(st) {
			fmt.Fprintln(out, rollbackAutoNote)
		}
		return nil
	}
	u.Restore = true // the user asked: put a removed window-less program back
	if !*check {
		defer func() { // the health check says why the last attempt did not work
			if !errors.Is(err, release.ErrDowngrade) {
				health.NoteUpdate(st, version, err)
			}
		}()
	}
	m, err := u.Fetch(ctx)
	if err != nil {
		if errors.Is(err, release.ErrPlaceholderKey) {
			return fmt.Errorf("%w. The owner has to run agent/scripts/gen-signing-key.sh and ship a build with the real key", err)
		}
		return err
	}
	a, err := u.Assess(m)
	if err != nil {
		return err
	}
	noteAssessment(st, a)
	if a.Action == release.ActUpdate {
		_ = st.RecordUpdate(a.Target, time.Now().UnixMilli())
	}
	fmt.Fprintf(out, "installed: %s\nupdate channel: %s\nserver target: %s", version, channelLine(st), a.Target)
	if a.PublishedAt != "" {
		fmt.Fprintf(out, " (published %s)", a.PublishedAt)
	}
	fmt.Fprintln(out)
	if a.MinVersion != "" {
		if c, err := release.Compare(version, a.MinVersion); err == nil && c < 0 {
			fmt.Fprintf(out, "this version is older than the minimum supported release (%s); please update\n", a.MinVersion)
		}
	}
	switch a.Action {
	case release.ActUpToDate:
		fmt.Fprintln(out, "up to date")
		if !*check {
			repairStart(st, out)
		}
		return nil
	case release.ActRefused:
		_, text := targetStatus(a, true)
		fmt.Fprintln(out, text)
		return release.ErrBelowFloor
	case release.ActStayOlder:
		fmt.Fprintln(out, "server target is older than the installed version: not downgrading")
		if *allowDown && !*check {
			break // the user asked for it explicitly; the signed floor still holds
		}
		if *check {
			return nil
		}
		return release.ErrDowngrade
	case release.ActRollback:
		if *check {
			fmt.Fprintf(out, "the server asks for an older version (roll back to %s): run foxsync update\n", a.Target)
			return nil
		}
		fmt.Fprintf(out, "the administrator chose a roll back to %s\n", a.Target)
	default:
		if *check && a.Repair {
			fmt.Fprintf(out, "the two programs are not a complete install of %s: run foxsync update to repair it\n", a.Target)
			return nil
		}
		if *check {
			fmt.Fprintf(out, "update available: run foxsync update\n")
			return nil
		}
	}
	res, err := u.Apply(ctx, m, a.Action == release.ActRollback || *allowDown)
	if err != nil {
		return err
	}
	_ = st.SetPendingUpdate(nil) // installed: the "update available" offer is gone (also for a still-running GUI or tray)
	if res.OnDisk {
		fmt.Fprintf(out, "%s is already installed on disk\n", res.To)
	} else if a.Repair {
		fmt.Fprintf(out, "repaired: both programs are %s again (a program was missing, or an earlier update or roll back was not complete)\n", res.To)
	} else {
		fmt.Fprintf(out, "updated %s -> %s (previous binary kept as %s; undo with: foxsync update --rollback)\n", res.From, res.To, res.Prev)
	}
	localui.Retire(st) // a running GUI server would keep serving the old version
	repairStart(st, out)
	restartNote(st, out)
	return nil
}

// repairStart puts back what starts foxsync at login (the scheduled task, the tray's entry) when something removed it,
// and starts the background sync when it does not run. Only for commands the user runs; what the owner removed with
// foxsync stays removed.
func repairStart(st *state.State, out io.Writer) {
	if autoRepairOff() {
		return
	}
	done, err := service.Repair(st, exePath)
	if err != nil {
		fmt.Fprintf(out, "%v\n", err)
	}
	for _, d := range done {
		fmt.Fprintln(out, "repaired:", d)
	}
	if cfg, err := st.LoadConfig(); err != nil || cfg.DeviceID == "" {
		return
	}
	ensureMenu(st, out)
	entries, err := desktop.Ensure(st.Env, exePath, service.OptOut(st.Env, "desktop"))
	if err != nil {
		fmt.Fprintf(out, "could not put the login entry back: %v\n", err)
	}
	for _, d := range entries {
		fmt.Fprintln(out, "repaired:", d)
	}
	if a, err := service.Ensure(st, exePath, io.Discard); err != nil {
		fmt.Fprintf(out, "could not start the background sync: %v\n", err)
	} else if a == service.ActionInstalled || a == service.ActionStartedUnit || a == service.ActionStartedProc {
		fmt.Fprintln(out, "the background sync was not running; started it")
	}
}

// restartNote restarts the systemd user service when that is the install method.
func restartNote(st *state.State, out io.Writer) {
	ok, err := service.RestartManaged(st.Env)
	switch {
	case err != nil:
		fmt.Fprintf(out, "could not restart the service: %v\n", err)
	case ok:
		fmt.Fprintln(out, "restarted the foxsync systemd user service")
	case runtime.GOOS == "windows":
		fmt.Fprintln(out, "the background sync notices the new version within a few seconds and restarts itself (so does the tray icon)")
	default:
		fmt.Fprintln(out, "a background daemon started by cron or autostart notices the new file within a few seconds and restarts itself (the tray does the same)")
	}
}

// restartSelf is what the daemon does after it updated its own binary: the systemd unit restarts
// it, otherwise it re-executes the new binary in place (the single-instance lock is
// close-on-exec, so the new process takes it).
func restartSelf(st *state.State, log func(msg string, kv ...any)) {
	if ok, err := service.RestartManaged(st.Env); ok {
		log("restart requested from systemd")
		return
	} else if err != nil {
		log("systemd restart failed; re-executing", "err", err)
	}
	if exePath == "" {
		log("cannot re-execute: unknown executable path")
		return
	}
	log("re-executing the new binary")
	if err := platform.ReExec(exePath, os.Args, os.Environ()); err != nil {
		log("re-exec failed; keeping the old process until the next restart", "err", err)
	}
}

// daemonCheckUpdate only looks: the version the server wants and whether installing it would be an update
// (used while automatic installs are off).
func daemonCheckUpdate(ctx context.Context, st *state.State) (string, bool, error) {
	u, err := updaterFor(st, "")
	if err != nil {
		return "", false, err
	}
	m, err := u.Fetch(ctx)
	if err != nil {
		return "", false, err
	}
	a, err := u.Assess(m)
	if err != nil {
		return "", false, err
	}
	noteAssessment(st, a)
	return a.Target, a.Action == release.ActUpdate, nil
}

// daemonAutoUpdate is the daemon's check. It installs exactly the version the server announced: never a newer one it
// found itself, never an older one unless the administrator marked an explicit roll back (and then never below the
// signed floor). It returns whether the binary on disk was replaced.
func daemonAutoUpdate(ctx context.Context, st *state.State) (updated bool, detail string, err error) {
	defer func() {
		if !errors.Is(err, release.ErrPlaceholderKey) {
			health.NoteUpdate(st, version, err)
		}
	}()
	u, err := updaterFor(st, "")
	if err != nil {
		return false, "", err
	}
	m, err := u.Fetch(ctx)
	if err != nil {
		return false, "", err
	}
	a, err := u.Assess(m)
	if err != nil {
		return false, "", err
	}
	noteAssessment(st, a)
	if !a.Installs() {
		return false, a.Summary(), nil
	}
	res, err := u.Apply(ctx, m, a.Action == release.ActRollback)
	if err != nil {
		return false, "", err
	}
	return res.Updated, strings.TrimSpace(res.From + " -> " + res.To), nil
}

// updateInfo is the GUI's view of the release state (Settings page).
func updateInfo(ctx context.Context, st *state.State) (map[string]any, error) {
	u, err := updaterFor(st, "")
	if err != nil {
		return nil, err
	}
	u.Restore = true // the GUI offers the same repair as foxsync update
	info := map[string]any{"dev": release.IsDev(version), "signing_configured": true}
	m, err := u.Fetch(ctx)
	if err != nil {
		if errors.Is(err, release.ErrPlaceholderKey) {
			info["signing_configured"] = false
			info["error"] = err.Error()
			return info, nil
		}
		if errors.Is(err, release.ErrBelowFloor) {
			info["floor"] = release.EffectiveFloor(st.UpdateFloor())
			info["status"], info["status_text"] = "refused", "refused: the server target is below the oldest version this computer accepts ("+release.EffectiveFloor(st.UpdateFloor())+")"
		}
		return nil, err
	}
	a, err := u.Assess(m)
	if err != nil {
		return nil, err
	}
	noteAssessment(st, a)
	if a.Action == release.ActUpdate {
		_ = st.RecordUpdate(a.Target, time.Now().UnixMilli())
	}
	unsupported := false
	if m.MinVersion != "" {
		if c, err := release.Compare(version, m.MinVersion); err == nil && c < 0 {
			unsupported = true
		}
	}
	code, text := targetStatus(a, autoInstallOn(st))
	info["latest"], info["target"], info["rollback"], info["floor"] = a.Target, a.Target, a.Rollback, a.Floor
	info["newer"], info["unsupported"], info["min_version"], info["published_at"] = a.Action == release.ActUpdate, unsupported, a.MinVersion, a.PublishedAt
	switch { // this answer is for a page: what can be clicked there comes before the command
	case code == "waiting":
		text = "waiting for you: use Install under Updates below (command: foxsync update)"
	case code == "refused":
		text += ". An administrator has to choose a newer version under Admin, Update control"
	}
	info["action"], info["status"], info["status_text"] = string(a.Action), code, text
	info["channel_text"] = channelLine(st)
	return info, nil
}

// updaterForRepair is updaterFor for a program that need not be the one running.
func updaterForRepair(st *state.State) func(string) (*release.Updater, error) {
	return func(server string) (*release.Updater, error) { return updaterFor(st, server) }
}
