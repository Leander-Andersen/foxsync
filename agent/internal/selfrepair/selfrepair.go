// Package selfrepair is the Repair of foxsync on Linux and macOS (DESIGN section 114): it checks one point after the
// other, puts right what it can and says for each what it found. It reads the settings and changes nothing of the sync
// state, the keys, the browser profiles or the enrolment.
package selfrepair

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"foxsync/internal/desktop"
	"foxsync/internal/paths"
	"foxsync/internal/release"
	"foxsync/internal/service"
	"foxsync/internal/state"
)

// What a point came to.
const (
	Fine   = "fine"
	Fixed  = "fixed"
	Failed = "failed" // wrong, or could not be checked, and not put right
)

// Point is one thing Repair looked at.
type Point struct {
	Name   string `json:"name"`
	Result string `json:"result"`
	Text   string `json:"text"`
}

// Options of one repair.
type Options struct {
	St *state.State
	// Exe is the person's own program file, which may be missing or damaged.
	Exe string
	// Server is used when the settings name none (the administrator's address).
	Server string
	// SystemEntry is the menu entry of the computer-wide package, "" without the package.
	SystemEntry string
	// Updater is the one updates use, for server.
	Updater func(server string) (*release.Updater, error)
	// Ensure and Restart start the background sync (tests replace them).
	Ensure  func(st *state.State, exe string) (string, error)
	Restart func(env paths.Env) (bool, error)
	Log     func(string)
	// Stuck: the background sync runs and gets nowhere, so it is started again.
	Stuck bool
}

// OK says whether nothing is left wrong.
func OK(points []Point) bool {
	for _, p := range points {
		if p.Result == Failed {
			return false
		}
	}
	return true
}

// Run repairs what can be repaired. Every point is looked at, whatever the ones before came to.
func Run(ctx context.Context, o Options) []Point {
	if o.Log == nil {
		o.Log = func(string) {}
	}
	if o.Ensure == nil {
		o.Ensure = func(st *state.State, exe string) (string, error) { return service.Ensure(st, exe, io.Discard) }
	}
	if o.Restart == nil {
		o.Restart = service.RestartManaged
	}
	var points []Point
	add := func(name, result, text string) {
		points = append(points, Point{name, result, text})
		o.Log(name + ": " + result + ". " + text)
	}

	cfg, err := o.St.LoadConfig()
	if err != nil {
		cfg = &state.Config{}
		add("Settings", Failed, "Your settings cannot be read ("+err.Error()+"). Repair does not change them.")
	} else {
		add("Settings", Fine, "Your settings can be read.")
	}
	server := cfg.Server
	if server == "" {
		server = o.Server
	}

	replaced, result, text := program(ctx, o, server)
	add("Program", result, text)
	there := isProgram(o.Exe)

	result, text = command(o)
	add("Command", result, text)

	result, text = menu(o, there)
	add("Menu entry", result, text)

	result, text = background(o, cfg, err, there, replaced)
	add("Background sync", result, text)
	return points
}

func isProgram(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular() && fi.Mode()&0o111 != 0
}

// program compares the person's program with the signed release and fetches it again when it is not that file.
func program(ctx context.Context, o Options, server string) (replaced bool, result, text string) {
	have := release.InstalledVersion(o.Exe)
	_, statErr := os.Stat(o.Exe)
	missing := errors.Is(statErr, os.ErrNotExist)
	state := "Your foxsync starts"
	if have != "" {
		state += " (version " + have + ")"
	}
	switch {
	case missing:
		state = "Your foxsync program is missing"
	case have == "":
		state = "Your foxsync program does not start"
	}
	if server == "" {
		if have != "" {
			return false, Failed, state + ", but it cannot be compared with the released file: no server address is known."
		}
		return false, Failed, state + ". No server address is known to fetch it from: open foxsync from the application menu and install it."
	}
	u, err := o.Updater(server)
	var res *release.Result
	if err == nil {
		dir := filepath.Dir(o.Exe)
		u.Exe, u.Restore = o.Exe, true
		if have != "" {
			u.Current = have
			res, err = u.RepairInto(ctx, have, dir)
		} else {
			var m *release.Manifest
			if m, err = u.Fetch(ctx); err == nil {
				res, err = u.InstallInto(ctx, m, dir)
			}
		}
	}
	switch {
	case err != nil && have != "":
		return false, Failed, state + ", but it could not be compared with the released file: " + err.Error()
	case err != nil:
		return false, Failed, state + " and could not be fetched again: " + err.Error()
	case !res.Updated && !isProgram(o.Exe):
		if err := os.Chmod(o.Exe, 0o755); err != nil {
			return false, Failed, "Your foxsync program may not be run: " + err.Error()
		}
		return true, Fixed, "Your foxsync program may be run again."
	case !res.Updated:
		return false, Fine, state + " and is the released file."
	case missing:
		return true, Fixed, "Your foxsync program was missing. It was fetched again (version " + res.To + ") and its signature checked."
	}
	return true, Fixed, "Your foxsync program was not the released file. It was fetched again (version " + res.To + ") and its signature checked."
}

// command: is there a `foxsync` to type?
func command(o Options) (string, string) {
	found, err := exec.LookPath("foxsync")
	if err == nil {
		return Fine, "The command foxsync is found (" + found + ")."
	}
	return Failed, "The folder " + filepath.Dir(o.Exe) + " is not in your PATH, so the command foxsync is not found. Add it in your shell's settings, or type the whole path."
}

func menu(o Options, there bool) (string, string) {
	env := o.St.Env
	optOut := service.OptOut(env, "desktop")
	if o.SystemEntry != "" {
		if _, err := os.Stat(o.SystemEntry); err != nil {
			return Failed, "The menu entry of the foxsync package is missing. Install the package again."
		}
	}
	if !there {
		if o.SystemEntry != "" {
			return Fine, "The menu entry of the package is there."
		}
		return Failed, "Not looked at: there is no program for it to start."
	}
	removed, err := desktop.Menu(env, o.Exe, optOut)
	if err != nil {
		return Failed, "The menu entry could not be put right: " + err.Error()
	}
	wrote, err := desktop.Ensure(env, o.Exe, optOut)
	if err != nil {
		return Failed, "The menu entries could not be put back: " + err.Error()
	}
	for _, l := range wrote {
		if strings.HasPrefix(l, desktop.NotePrefix) {
			return Failed, strings.TrimPrefix(l, desktop.NotePrefix)
		}
	}
	switch {
	case len(removed)+len(wrote) > 0:
		return Fixed, "The menu entries were put back."
	case optOut:
		return Fine, "You switched the menu entry off; it stays off."
	}
	return Fine, "The menu entry is there."
}

func background(o Options, cfg *state.Config, cfgErr error, there, replaced bool) (string, string) {
	env := o.St.Env
	switch {
	case cfgErr != nil:
		return Failed, "Not looked at: the settings cannot be read."
	case cfg.Server == "" || cfg.DeviceID == "":
		return Fine, "Nothing runs yet: this computer is not signed in."
	case service.OptOut(env, "service"):
		return Fine, "You switched the background sync off; it stays off."
	case !there:
		return Failed, "It cannot run without the program."
	}
	installed := false
	if service.InstalledMethod(env) == "" {
		if _, err := service.Install(env, o.Exe, service.Options{}); err != nil {
			return Failed, "The start at sign-in could not be put back: " + err.Error()
		}
		installed = true
	}
	if o.St.UserPaused() {
		if installed {
			return Fixed, "It starts at sign-in again. It is paused, because you paused it."
		}
		return Fine, "It is paused, because you paused it."
	}
	restarted := false
	if replaced || o.Stuck {
		ok, err := o.Restart(env)
		if err != nil {
			return Failed, "It could not be restarted: " + err.Error()
		}
		restarted = ok
	}
	action, err := o.Ensure(o.St, o.Exe)
	switch {
	case err != nil:
		return Failed, "It could not be started: " + err.Error()
	case installed:
		return Fixed, "It starts at sign-in again and runs."
	case restarted:
		return Fixed, "It was restarted."
	case action == service.ActionRunning:
		return Fine, "It runs."
	case action == service.ActionInstalled || action == service.ActionStartedUnit || action == service.ActionStartedProc:
		return Fixed, "It was not running and was started."
	}
	return Failed, fmt.Sprintf("It is not running (%s).", action)
}
