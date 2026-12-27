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
	"foxsync/internal/setup"
	"foxsync/internal/state"
)

// handOver runs this person's own foxsync when this program is a starter and there is one, and ends with its status.
// version, help and setup are the starter's own.
func handOver(args []string) (code int, handed bool) {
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
	code, ran, err := platform.HandOver(own, args)
	if !ran {
		fmt.Fprintln(os.Stderr, "foxsync: your own foxsync does not start:", err)
		return 1, false
	}
	return code, true
}

// notInstalled: this program is a starter and the person has no foxsync of their own yet. Root is left alone: it is
// never handed over.
func notInstalled(st *state.State) bool {
	if !platform.Starter(exePath) || runtime.GOOS != "windows" && platform.Elevated() {
		return false
	}
	name := "foxsync"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	_, err := os.Stat(filepath.Join(installDir(st.Env), name))
	return err != nil
}

// onStarter says what a starter without an own copy does with a command: handled is false for the commands it may run
// itself.
func onStarter(ctx context.Context, st *state.State, cmd string, rest []string, in io.Reader, out io.Writer) (handled bool, err error) {
	switch cmd {
	case "version", "help", "setup", "ui", "doctor", "hardware", "link":
		return false, nil
	case "gui":
	default:
		return true, errors.New("foxsync is not installed for your account yet; run: foxsync setup --server https://… (or open foxsync from the application menu)")
	}
	policy := setup.PolicyServer()
	if runtime.GOOS == "windows" {
		return true, showWindow(ctx, st, "")
	}
	if localui.HasDisplay() {
		return true, openPage(ctx, st, "/connect-to", out)
	}
	// a terminal without a desktop: asked there
	f, ok := in.(*os.File)
	if !ok || !isTTY(f) {
		return true, errors.New("foxsync is not installed for your account yet; run: foxsync setup --server https://…")
	}
	args := []string{}
	if setup.Origin(policy) == "" {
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
		} else if cfg.DeviceID != "" && cfg.Server == origin {
			route = "" // the overview
		}
	}
	return openPage(ctx, st, route, out)
}

// installForPage is the starter's page saying Connect: install, then let the installed foxsync serve a new page.
func installForPage(st *state.State) func(context.Context, string, func(string)) error {
	return func(ctx context.Context, origin string, log func(string)) error {
		r, err := install(ctx, st, origin, log)
		if err != nil {
			return errors.New(setup.PlainError(err, origin))
		}
		st.ClearUISession(os.Getpid()) // the installed program starts its own page instead of reusing this one
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		openInstalled(cctx, r.Exe, origin, io.Discard)
		return nil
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
