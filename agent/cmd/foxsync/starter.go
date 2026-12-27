package main

// Starting foxsync without the command line: the window, the foxsync:// link and the computer-wide starter
// (DESIGN section 102).

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"foxsync/internal/link"
	"foxsync/internal/localui"
	"foxsync/internal/paths"
	"foxsync/internal/platform"
	"foxsync/internal/release"
	"foxsync/internal/setup"
	"foxsync/internal/state"
)

// What handOver found: why a starter goes on by itself although the person has a foxsync.
var (
	handOverErr error // it could not be started
	ownTooOld   bool  // it does not know the foxsync:// link, which the starter then handles itself
)

// handOver runs this person's own foxsync when this program is a starter and there is one, and ends with its status.
// version, help and setup are the starter's own. Without a handover, a starter may only do what onStarter allows.
func handOver(args []string) (code int, handed bool) {
	// read once by platform.Own below; nothing that this program starts may inherit it
	defer os.Unsetenv(platform.HandedOverEnv)
	if len(args) > 0 {
		switch args[0] {
		case "version", "--version", "help", "-h", "--help", "setup":
			return 0, false
		}
	}
	env, err := paths.Resolve()
	if err != nil {
		return 0, false
	}
	own := platform.Own(exePath, installDir(env))
	if own == "" {
		return 0, false
	}
	if len(args) == 0 && !knowsLink(release.InstalledVersion(own)) {
		args = []string{"gui"} // foxsync 0.12 started without a command only prints its help: the menu entry would do nothing
	}
	if len(args) > 0 && args[0] == "link" {
		if v := release.InstalledVersion(own); v != "" && !knowsLink(v) {
			if !linkToItsOwnServer(args[1:]) {
				ownTooOld = true
				return 0, false
			}
			args = []string{"gui"} // connected to the server of the link: that foxsync opens
		}
	}
	code, ran, err := platform.HandOver(own, args)
	if !ran {
		handOverErr = err
		fmt.Fprintln(os.Stderr, "foxsync: your own foxsync does not start:", err)
		return 1, false
	}
	return code, true
}

// knowsLink: foxsync 0.13 is the first that opens foxsync:// links and asks before it connects (DESIGN section 102).
func knowsLink(version string) bool {
	var major, minor int
	n, _ := fmt.Sscanf(version, "%d.%d", &major, &minor)
	return n == 2 && (major > 0 || minor >= 13)
}

func linkToItsOwnServer(args []string) bool {
	if len(args) != 1 {
		return false
	}
	origin, ok := link.Parse(args[0])
	st, err := state.Open()
	if !ok || err != nil {
		return false
	}
	cfg, err := st.LoadConfig()
	return err == nil && cfg.DeviceID != "" && setup.Origin(cfg.Server) == origin
}

// notInstalled: this program is a starter that was not handed over to a foxsync of the person's own, whatever the
// reason (there is none, it cannot be used or started, root). It then runs nothing with the person's settings that
// onStarter does not allow.
func notInstalled(*state.State) bool { return platform.Starter(exePath) }

// brokenOwn says why a starter has to repair the person's own foxsync ("" there is none, or nothing is wrong with it).
func brokenOwn(env paths.Env) string {
	names := []string{"foxsync"}
	if runtime.GOOS == "windows" {
		names = []string{"foxsync.exe", platform.GUIName}
	}
	there := 0
	for _, n := range names {
		if _, err := os.Stat(filepath.Join(installDir(env), n)); err == nil {
			there++
		}
	}
	switch {
	case there == 0 || ownTooOld:
		return ""
	case handOverErr != nil:
		return "Your own foxsync does not start. It may be damaged, or blocked by antivirus software or your organisation."
	}
	return "Your own foxsync cannot be used, or a part of it is missing."
}

// onStarter says what a starter without an own copy does with a command: handled is false for the commands it may run
// itself.
func onStarter(ctx context.Context, st *state.State, cmd string, rest []string, in io.Reader, out io.Writer) (handled bool, err error) {
	switch cmd {
	case "version", "help", "setup", "ui", "doctor", "hardware", "link":
		return false, nil
	case "gui":
	default:
		if why := brokenOwn(st.Env); why != "" {
			if handOverErr != nil {
				why += " (" + handOverErr.Error() + ")"
			}
			return true, errors.New(why + " Repair it with: foxsync setup")
		}
		return true, errors.New("foxsync is not installed for your account yet; run: foxsync setup --server https://… (or open foxsync from the application menu)")
	}
	why := brokenOwn(st.Env)
	if why != "" && runtime.GOOS != "windows" { // the window says it itself
		fmt.Fprintln(out, why)
	}
	admin := setup.AdminServer()
	if runtime.GOOS == "windows" {
		return true, showWindow(ctx, st, "")
	}
	// with a desktop the question is on foxsync's own page; in a terminal without one it is asked there
	f, ok := in.(*os.File)
	if localui.HasDisplay() || !ok || !isTTY(f) {
		return true, openPage(ctx, st, "/connect-to", out)
	}
	args := []string{}
	if cfg, err := st.LoadConfig(); err != nil {
		return true, err
	} else if admin == "" && cfg.DeviceID == "" {
		fmt.Fprint(out, "foxsync is not installed for your account yet. The address of your foxsync server: ")
		var ans string
		_, _ = fmt.Fscanln(in, &ans)
		origin := setup.Origin(strings.TrimSpace(ans))
		if origin == "" {
			return true, errors.New("that is not a server address; nothing was changed")
		}
		args = []string{"--server", origin}
	}
	return true, cmdSetup(ctx, st, args, in, out)
}

// linkPause is how soon after one link another is dropped: a website can ask for many.
var linkPause = 5 * time.Second

// linkTurn says whether a link may open a page now.
func linkTurn(st *state.State) bool {
	if err := os.MkdirAll(st.Env.DataDir, 0o700); err != nil {
		return true
	}
	unlock, err := st.TryLock("link.lock")
	if err != nil {
		return false // another link is being handled right now
	}
	defer unlock()
	stamp := filepath.Join(st.Env.DataDir, "link.last")
	if fi, err := os.Stat(stamp); err == nil {
		if d := time.Since(fi.ModTime()); d >= 0 && d < linkPause {
			return false
		}
	}
	_ = os.WriteFile(stamp, nil, 0o600)
	return true
}

// openPage opens the local page at route, or prints its address (a variable for tests).
var openPage = func(ctx context.Context, st *state.State, route string, out io.Writer) error {
	if _, err := localui.EnsureServer(ctx, st, exePath); err != nil {
		return err
	}
	url, err := localui.LaunchURL(ctx, st, route)
	if err != nil {
		return err
	}
	if !localui.OpenBrowser(url) {
		fmt.Fprintln(out, url)
	}
	return nil
}

// cmdLinkURL is `foxsync link foxsync://connect/<host>`, what the browser runs for a link: exactly one argument, and
// all it does is open the local page at the question. Nothing is saved or contacted before the person says so.
func cmdLinkURL(ctx context.Context, st *state.State, args []string, out io.Writer) error {
	origin, ok := "", false
	if len(args) == 1 {
		origin, ok = link.Parse(args[0])
	}
	if ok && runtime.GOOS == "windows" && notInstalled(st) {
		return showWindow(ctx, st, origin)
	}
	route := "/connect-to?bad=1" // the link itself is never repeated
	if ok {
		route = "/connect-to?server=" + strings.TrimPrefix(origin, "https://")
		if cfg, err := st.LoadConfig(); err != nil {
			return err
		} else if cfg.DeviceID != "" && setup.Origin(cfg.Server) == origin {
			route = "" // the overview
		}
	}
	if !linkTurn(st) {
		return nil
	}
	return openPage(ctx, st, route, out)
}

// installForPage is the starter's page saying Connect: install, then let the installed foxsync serve a new page.
func installForPage(st *state.State) func(context.Context, string, func(string)) error {
	older := "" // the server whose older version the person was told about: asking again accepts it
	return func(ctx context.Context, origin string, log func(string)) error {
		r, err := install(ctx, st, origin, log, older == origin)
		var o *setup.OlderError
		if errors.As(err, &o) {
			older = origin
			return errors.New(o.Error() + " Press Connect again to install it.")
		}
		if err != nil {
			return errors.New(setup.PlainError(err, origin))
		}
		st.ClearUISession(os.Getpid()) // the installed program starts its own page instead of reusing this one
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		return openInstalled(cctx, r, origin, true, io.Discard)
	}
}

// noArguments is a start without a command: on Windows the setup window or the page, elsewhere the page for a starter.
// handled is false when the list of commands is right.
func noArguments(ctx context.Context, out io.Writer) (handled bool, err error) {
	starter := platform.Starter(exePath)
	mode := setup.ShowHelp
	if runtime.GOOS == "windows" {
		_, err := os.Stat(filepath.Join(filepath.Dir(exePath), "foxsync.exe"))
		mode = setup.StartMode(filepath.Base(exePath), platform.GUIProgram(exePath), err == nil, starter)
	} else if starter {
		mode = setup.OpenPage
	}
	if mode == setup.ShowHelp {
		return false, nil
	}
	st, err := state.Open() // creates nothing: looking at the window and cancelling leaves no trace
	if err != nil {
		return true, err
	}
	if mode == setup.ShowWindow {
		return true, showWindow(ctx, st, "")
	}
	if notInstalled(st) {
		_, err := onStarter(ctx, st, "gui", nil, os.Stdin, out)
		return true, err
	}
	return true, cmdGUI(ctx, st, nil, out, out)
}
