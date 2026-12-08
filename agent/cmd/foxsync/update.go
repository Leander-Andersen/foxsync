package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"strings"
	"time"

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
func init() { localui.ExpectVersion = version }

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
		return nil, errors.New("this computer is not enrolled; pass --server <origin>")
	}
	return &release.Updater{Server: server, Current: version, Exe: exePath}, nil
}

func cmdUpdate(ctx context.Context, st *state.State, args []string, out, errw io.Writer) error {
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
		return nil
	}
	m, err := u.Fetch(ctx)
	if err != nil {
		if errors.Is(err, release.ErrPlaceholderKey) {
			return fmt.Errorf("%w. The owner has to run agent/scripts/gen-signing-key.sh and ship a build with the real key", err)
		}
		return err
	}
	stt, err := u.Compare(m)
	if err != nil {
		return err
	}
	noteUpdateState(st, stt)
	fmt.Fprintf(out, "installed: %s\nlatest:    %s", version, stt.Latest)
	if stt.PublishedAt != "" {
		fmt.Fprintf(out, " (published %s)", stt.PublishedAt)
	}
	fmt.Fprintln(out)
	if stt.Unsupported {
		fmt.Fprintf(out, "this version is older than the minimum supported release (%s); please update\n", stt.MinVersion)
	}
	switch {
	case !stt.Newer && !stt.Older:
		fmt.Fprintln(out, "up to date")
		return nil
	case stt.Older && !*allowDown:
		fmt.Fprintln(out, "the published release is older than the installed one; not downgrading (use --allow-downgrade)")
		if *check {
			return nil
		}
		return release.ErrDowngrade
	case *check:
		fmt.Fprintf(out, "update available: run foxsync update\n")
		return nil
	}
	res, err := u.Apply(ctx, m, *allowDown)
	if err != nil {
		return err
	}
	_ = st.SetPendingUpdate(nil) // installed: the "update available" offer is gone (also for a still-running GUI or tray)
	if res.OnDisk {
		fmt.Fprintf(out, "%s is already installed on disk\n", res.To)
	} else {
		fmt.Fprintf(out, "updated %s -> %s (previous binary kept as %s; undo with: foxsync update --rollback)\n", res.From, res.To, res.Prev)
	}
	localui.Retire(st) // a running GUI server would keep serving the old version
	restartNote(st, out)
	return nil
}

// restartNote restarts the systemd user service when that is the install method.
func restartNote(st *state.State, out io.Writer) {
	ok, err := service.RestartManaged(st.Env)
	switch {
	case err != nil:
		fmt.Fprintf(out, "could not restart the service: %v\n", err)
	case ok:
		fmt.Fprintln(out, "restarted the foxsync systemd user service")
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

// noteUpdateState records (or clears) the "update available" note after a manual look at the release.
func noteUpdateState(st *state.State, stt *release.Status) {
	if stt.Newer {
		_ = st.RecordUpdate(stt.Latest, time.Now().UnixMilli())
	} else {
		_ = st.SetPendingUpdate(nil)
	}
}

// daemonCheckUpdate only looks: the latest published version and whether it is newer than this binary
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
	stt, err := u.Compare(m)
	if err != nil {
		return "", false, err
	}
	return stt.Latest, stt.Newer, nil
}

// daemonAutoUpdate is the daemon's daily check. It never downgrades. It returns whether the binary
// on disk was replaced.
func daemonAutoUpdate(ctx context.Context, st *state.State) (bool, string, error) {
	u, err := updaterFor(st, "")
	if err != nil {
		return false, "", err
	}
	m, err := u.Fetch(ctx)
	if err != nil {
		return false, "", err
	}
	stt, err := u.Compare(m)
	if err != nil {
		return false, "", err
	}
	if stt.Unsupported {
		return false, "", fmt.Errorf("this version is older than the minimum supported release %s", stt.MinVersion)
	}
	if !stt.Newer {
		return false, "up to date (" + stt.Latest + ")", nil
	}
	res, err := u.Apply(ctx, m, false)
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
	info := map[string]any{"dev": release.IsDev(version), "signing_configured": true}
	m, err := u.Fetch(ctx)
	if err != nil {
		if errors.Is(err, release.ErrPlaceholderKey) {
			info["signing_configured"] = false
			info["error"] = err.Error()
			return info, nil
		}
		return nil, err
	}
	stt, err := u.Compare(m)
	if err != nil {
		return nil, err
	}
	noteUpdateState(st, stt)
	info["latest"], info["newer"], info["unsupported"], info["min_version"], info["published_at"] = stt.Latest, stt.Newer, stt.Unsupported, stt.MinVersion, stt.PublishedAt
	return info, nil
}
