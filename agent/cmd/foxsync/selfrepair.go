package main

// Repair and Remove on Linux and macOS (DESIGN section 114). With the .deb it is the computer-wide program that does
// it, so that it works when the person's own foxsync is missing or damaged.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"

	"foxsync/internal/health"
	"foxsync/internal/localui"
	"foxsync/internal/paths"
	"foxsync/internal/platform"
	"foxsync/internal/selfrepair"
	"foxsync/internal/setup"
	"foxsync/internal/state"
	"foxsync/internal/uninstall"
)

// ownProgram is the program that Repair and Remove are about: exe itself, or the person's copy when exe is the
// computer-wide one.
func ownProgram(env paths.Env, exe string) string {
	if platform.Starter(exe) {
		return filepath.Join(installDir(env), "foxsync")
	}
	return exe
}

func selfRepair(ctx context.Context, st *state.State, exe string, log func(string)) []selfrepair.Point {
	restoreChannel(st)
	o := selfrepair.Options{St: st, Exe: ownProgram(st.Env, exe), Server: setup.AdminServer(), Updater: updaterForRepair(st), Log: log}
	if platform.Starter(exe) {
		if real, err := filepath.EvalSymlinks(exe); err == nil { // /usr/lib/foxsync/foxsync, its share folder beside lib
			o.SystemEntry = filepath.Join(filepath.Dir(real), "..", "..", "share", "applications", "foxsync.desktop")
		}
	}
	rep := health.Check(health.Env{St: st, Exe: o.Exe, Version: version})
	o.Stuck = slices.ContainsFunc(rep.Problems, func(p health.Problem) bool {
		return p.Code == health.SyncFailing || p.Code == health.ServerUnreachable
	})
	points := selfrepair.Run(ctx, o)
	if slices.ContainsFunc(points, func(p selfrepair.Point) bool { return p.Name == "Program" && p.Result == selfrepair.Fixed }) {
		_ = st.UpdateHealth(func(n *state.HealthNote) { n.Update = nil })
	}
	return points
}

// repairCommand is `foxsync repair`: in a window when one is asked for and can be shown, else as text.
func repairCommand(ctx context.Context, st *state.State, exe string, window bool, out io.Writer) error {
	if window && localui.HasDisplay() {
		return openPage(ctx, st, "/repair", out)
	}
	points := selfRepair(ctx, st, exe, func(l string) { fmt.Fprintln(out, l) })
	if !selfrepair.OK(points) {
		fmt.Fprintln(out, "Not everything could be put right.")
		return &exitError{2, ""}
	}
	if !platform.Starter(exe) {
		printHealth(out, health.Check(healthEnv(st)))
		return nil
	}
	fmt.Fprintln(out, "Repair is done.")
	return nil
}

// linuxStarterRepair: `repair` on the computer-wide program is never handed to the person's copy, which may be the
// thing that is broken.
func linuxStarterRepair(args []string) (code int, done bool) {
	if len(args) == 0 || args[0] != "repair" || !platform.Starter(exePath) {
		return 0, false
	}
	window := len(args) == 2 && args[1] == "--window"
	if len(args) > 1 && !window {
		fmt.Fprintln(os.Stderr, "usage: foxsync repair")
		return 2, true
	}
	if platform.Elevated() {
		fmt.Fprintln(os.Stderr, "foxsync: run this as yourself, not as root: foxsync is installed per person")
		return 1, true
	}
	if window { // the page is then served by this program too, not handed to the person's copy
		_ = os.Setenv(platform.HandedOverEnv, "1")
	}
	st, err := state.Open()
	if err == nil {
		err = repairCommand(context.Background(), st, exePath, window, os.Stdout)
	}
	var e *exitError
	switch {
	case errors.As(err, &e):
		return e.code, true
	case err != nil:
		fmt.Fprintln(os.Stderr, "foxsync:", err)
		return 1, true
	}
	return 0, true
}

// pageRepair gives the local page its Repair and Remove. On Windows the installer's window does that: nothing changes.
func pageRepair(st *state.State, o *localui.Options) {
	if runtime.GOOS == "windows" {
		return
	}
	starter, own := platform.Starter(exePath), ownProgram(st.Env, exePath)
	installed := func() bool {
		_, err := os.Stat(own)
		return err == nil
	}
	o.SelfRepair = func(ctx context.Context, log func(string)) []selfrepair.Point {
		return selfRepair(ctx, st, exePath, log)
	}
	o.Computer = func() localui.ComputerInfo { return localui.ComputerInfo{Installed: installed(), Package: starter} }
	if starter {
		// this program never becomes the one that runs in the background or stands in the menu
		o.EnsureDaemon, o.EnsureDesktop = nil, nil
		o.Uninstall = func(ctx context.Context, forget bool, log func(string)) (any, error) {
			r, err := uninstall.Run(ctx, st, uninstall.Options{Exe: own, Forget: forget, OwnLog: "ui.log", Log: log})
			if err == nil {
				r.Notes = append(r.Notes, "The foxsync package of this computer stays, with its menu entry. Remove it in your software centre.")
			}
			return r, err
		}
	}
}
