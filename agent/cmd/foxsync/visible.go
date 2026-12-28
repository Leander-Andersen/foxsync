package main

// Windows: foxsync is one visible program (DESIGN section 120). Its icon by the clock is there whenever it syncs in the
// background, and "Quit foxsync" there stops the syncing with it.

import (
	"fmt"
	"io"
	"os/exec"
	"runtime"

	"foxsync/internal/platform"
	"foxsync/internal/service"
	"foxsync/internal/state"
	"foxsync/internal/tray"
)

// goos is a variable for tests.
var goos = runtime.GOOS

// trayIsTheProgram: on Windows the tray is started at sign-in, so it starts the sync at once and Quit ends both.
func trayIsTheProgram(o *tray.Options, st *state.State, log io.Writer) {
	if goos != "windows" {
		return
	}
	o.EnsureNow = true
	o.OnQuit = func() {
		if _, err := service.StopBackground(st.Env, exePath); err != nil {
			fmt.Fprintln(log, "quit: the background sync did not stop:", err)
		}
	}
}

// showTray starts the icon beside a background sync that has none (Windows).
func showTray(st *state.State, log io.Writer) {
	if goos != "windows" || autoRepairOff() || exePath == "" {
		return
	}
	unlock, err := st.TryLock("tray.lock")
	if err != nil {
		return // it is there
	}
	unlock()
	if err := startTray(platform.BackgroundExe(exePath)); err != nil {
		fmt.Fprintln(log, "the tray icon could not be started:", err)
	}
}

var startTray = func(exe string) error {
	c := exec.Command(exe, "tray")
	platform.Detach(c)
	if err := c.Start(); err != nil {
		return err
	}
	return c.Process.Release()
}

// wake: somebody opened foxsync; on Windows that also starts the sync again after "Quit foxsync".
var wake = func(st *state.State, log io.Writer) {
	if goos != "windows" {
		return
	}
	if cfg, err := st.LoadConfig(); err == nil && cfg.DeviceID != "" {
		ensureDaemon(st, log)
	}
}
