package main

// What the MSI for one person runs (DESIGN section 120). All of it is the installed program, started by Windows
// Installer as the person who installs.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"foxsync/internal/desktop"
	"foxsync/internal/localui"
	"foxsync/internal/service"
	"foxsync/internal/setup"
	"foxsync/internal/state"
	"foxsync/internal/tray"
	"foxsync/internal/uninstall"
)

// cmdQuit closes all of foxsync that runs for this person: the window's server, the icon and the background sync.
// Nothing about how it starts is changed. Before an upgrade the MSI runs it, so no file is in use.
func cmdQuit(st *state.State, args ...string) error {
	localui.Quit(st)
	_, terr := tray.StopRunning(st, 10*time.Second)
	ran, serr := service.StopBackground(st.Env, exePath)
	// the installer asks this way: what ran is started again when it is done, also after a quiet install
	if ran && slices.Contains(args, "--for-install") {
		serr = errors.Join(serr, os.WriteFile(st.DataPath(resumeFile), []byte("foxsync ran in the background before the install\n"), 0o600))
	}
	return errors.Join(terr, serr)
}

const resumeFile = "resume-after-install"

// cmdMSIResume is the MSI's last step: the background sync that ran before the install runs again. One that did not is
// left alone.
func cmdMSIResume(st *state.State, errw io.Writer) error {
	mark := st.DataPath(resumeFile)
	if _, err := os.Stat(mark); err != nil {
		return nil
	}
	if err := os.Remove(mark); err != nil {
		return err
	}
	resumeSync(st, errw)
	return nil
}

// resumeSync is a variable for tests.
var resumeSync = ensureDaemon

// closeRunning is a variable for tests.
var closeRunning = func(st *state.State) error { return cmdQuit(st) }

// cmdMSIRemove is what the MSI's Uninstall asks of foxsync before it removes the files: close, take away what starts it
// and what it wrote beside the programs. Settings and keys stay.
func cmdMSIRemove(st *state.State, out io.Writer) error {
	errs := []error{cmdQuit(st)}
	say := func(done []string, err error) {
		for _, d := range done {
			fmt.Fprintln(out, d)
		}
		errs = append(errs, err)
	}
	say(service.Uninstall(st.Env, service.Options{}))
	say(desktop.RemoveInstall(st.Env, exePath, false))
	say(uninstall.Leftovers(exePath, false))
	return errors.Join(errs...)
}

// welcomeServer is the server a fresh install is asked about ("" none): the administrator's, or the one in the name of
// the downloaded installer. Nothing contacts it before the person says yes on foxsync's page.
func welcomeServer(cfg *state.Config, msiProperty, msiFile string) string {
	if cfg.DeviceID != "" {
		return ""
	}
	origin := setup.Origin(msiProperty)
	if origin == "" {
		origin = setup.Origin(setup.ServerFromFileName(filepath.Base(strings.ReplaceAll(msiFile, `\`, "/"))))
	}
	return strings.TrimPrefix(origin, "https://")
}

// cmdWelcome is the MSI's "Open foxsync".
func cmdWelcome(ctx context.Context, st *state.State, args []string, out, errw io.Writer) error {
	cfg, err := st.LoadConfig()
	if err != nil {
		return err
	}
	// a foxsync older than "quit" was not closed by the installer and still runs the old program: close it now, so what
	// starts next is the installed one
	if err := closeRunning(st); err != nil {
		fmt.Fprintln(errw, "the foxsync that ran before did not close:", err)
	}
	ensureDesktop(st, errw)
	msi := ""
	if len(args) > 0 {
		msi = args[0]
	}
	if host := welcomeServer(cfg, setup.InstallerServer(), msi); host != "" {
		return cmdGUI(ctx, st, []string{"--ask", host}, out, errw)
	}
	return cmdGUI(ctx, st, nil, out, errw)
}
