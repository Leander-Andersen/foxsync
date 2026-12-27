package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"foxsync/internal/desktop"
	"foxsync/internal/paths"
	"foxsync/internal/platform"
	"foxsync/internal/service"
	"foxsync/internal/setup"
	"foxsync/internal/state"
)

// setupRun runs the installed program; setupStart starts it and lets it run on (variables for tests).
var (
	setupRun = func(ctx context.Context, out io.Writer, exe string, args ...string) error {
		cmd := exec.CommandContext(ctx, exe, args...)
		platform.NoWindow(cmd)
		var said bytes.Buffer
		cmd.Stdout, cmd.Stderr, cmd.WaitDelay = &said, &said, 10*time.Second
		err := cmd.Run()
		if out != nil {
			_, _ = out.Write(said.Bytes())
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			lines := strings.Split(strings.TrimSpace(said.String()), "\n")
			return fmt.Errorf("%w: %s", err, lines[len(lines)-1])
		}
		return err
	}
	setupStart = func(exe string, args ...string) error {
		cmd := exec.Command(exe, args...)
		platform.Detach(cmd)
		if err := cmd.Start(); err != nil {
			return err
		}
		return cmd.Process.Release()
	}
)

// installDir is the folder of this person's own programs.
func installDir(env paths.Env) string {
	if runtime.GOOS == "windows" {
		return env.DataDir // %LOCALAPPDATA%\foxsync, as install.ps1 has it
	}
	return filepath.Join(env.Home, ".local", "bin")
}

// foxsync setup [--server <origin>] [--yes]: install or repair foxsync for this person from a server (DESIGN section 102).
func cmdSetup(ctx context.Context, st *state.State, args []string, in io.Reader, out io.Writer) error {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	server := fs.String("server", "", "the server to install from")
	yes := fs.Bool("yes", false, "do it without asking")
	if pos, err := parse(fs, args); err != nil {
		return err
	} else if len(pos) > 0 {
		return usageErr("setup takes no arguments")
	}
	cfg, err := st.LoadConfig()
	if err != nil {
		return err
	}
	connected := ""
	if cfg.DeviceID != "" {
		connected = cfg.Server
	}
	origin, _, locked := setup.Addresses{Connected: connected, Policy: setup.PolicyServer(), MSI: setup.InstallerServer(),
		FileName: setup.ServerFromFileName(filepath.Base(exePath))}.Pick()
	if *server != "" {
		typed := setup.Origin(*server)
		if typed == "" {
			return usageErr("%q is not a server address (https://…)", *server)
		}
		if locked && typed != origin {
			if connected != "" {
				return fmt.Errorf("this computer is connected to %s, not to %s. Nothing was changed. To change the address: in foxsync, Settings, Change address", connected, typed)
			}
			return fmt.Errorf("your administrator set the server of this computer to %s, not %s. Nothing was changed", origin, typed)
		}
		origin = typed
	}
	if origin == "" {
		return usageErr("say which server: foxsync setup --server https://…")
	}
	if err := confirmTyped(in, out, *yes, "Install foxsync from "+origin+" for your account?", "this installs foxsync"); err != nil {
		return err
	}
	if platform.Elevated() {
		fmt.Fprintln(out, "note: foxsync is installed for this account only; it does not need administrator rights")
	}
	say := func(l string) { fmt.Fprintln(out, l) }
	r, err := install(ctx, st, origin, say, *yes)
	var older *setup.OlderError
	if errors.As(err, &older) {
		if err := confirmTyped(in, out, false, older.Error()+" Install it?", older.Error()); err != nil {
			return err
		}
		r, err = install(ctx, st, origin, say, true)
	}
	if err != nil {
		return err
	}
	fmt.Fprintln(out, "foxsync "+r.Version+" is installed.")
	if err := openInstalled(ctx, r, origin, false, out); err != nil {
		fmt.Fprintln(out, err) // installed all the same
	}
	return nil
}

// install puts foxsync from origin into this person's folder, or repairs it; a computer connected to another server is
// refused with nothing changed.
func install(ctx context.Context, st *state.State, origin string, log func(string), olderOK bool) (*setup.Result, error) {
	cfg, err := st.LoadConfig()
	if err != nil {
		return nil, err
	}
	connected := ""
	if cfg.DeviceID != "" {
		connected = cfg.Server
	}
	u, err := updaterFor(st, origin)
	if err != nil {
		return nil, err
	}
	u.Restore = true
	u.RaiseFloor = func(v string) {
		_ = os.MkdirAll(st.Env.DataDir, 0o700)
		st.RaiseUpdateFloor(v)
	}
	return setup.Install(ctx, setup.Options{Dir: installDir(st.Env), Connected: connected, Server: origin, Updater: u, OlderOK: olderOK,
		Off: func(step string) bool {
			return service.OptOut(st.Env, map[string]string{"install-service": "service", "install-desktop": "desktop"}[step])
		},
		Register: func(dir string) error { return desktop.AddInstall(st.Env, filepath.Join(dir, "foxsync.exe")) },
		Run:      func(ctx context.Context, exe string, args ...string) error { return setupRun(ctx, nil, exe, args...) },
		Log:      log})
}

// startedAsAdministrator is a variable for tests.
var startedAsAdministrator = platform.StartedAsAdministrator

// openInstalled starts the tray of the installed foxsync and opens its page, which finishes the setup. With ask, the
// address was not typed by the person in a terminal: the page shows it once more and connects only on their yes, so
// that a server which approves a computer by itself leads nowhere without it. What could not be done is returned in
// words for the person.
func openInstalled(ctx context.Context, r *setup.Result, origin string, ask bool, out io.Writer) error {
	if startedAsAdministrator() { // what is started from here would have those rights, the browser too
		return setup.Notice("foxsync is installed. Start it from the Start menu to finish the setup.")
	}
	if err := setupStart(platform.BackgroundExe(r.Exe), "tray"); err != nil {
		fmt.Fprintln(out, "Could not start the tray icon now; it starts at the next sign-in.")
	}
	args := []string{"gui"}
	switch {
	case origin == "":
	case !ask || !strings.HasPrefix(origin, "https://"): // http is this computer itself, which no link can name
		args = append(args, "--server", origin)
	case knowsLink(r.Version):
		args = append(args, "--ask", setup.Shown(origin))
		// an older foxsync would connect by itself to an address it is given: the person types it there instead
	}
	if err := setupRun(ctx, out, r.Exe, args...); err != nil {
		return setup.Notice("foxsync is installed, but it could not be opened. Open it from the Start menu or the application menu to finish the setup.")
	}
	return nil
}
