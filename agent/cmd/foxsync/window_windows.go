//go:build windows

package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"

	"foxsync/internal/platform"
	"foxsync/internal/setup"
	"foxsync/internal/state"
)

// showWindow is the setup window; fromLink is the server of a confirmed foxsync:// link ("" none).
func showWindow(ctx context.Context, st *state.State, fromLink string) error {
	cfg, err := st.LoadConfig()
	if err != nil {
		return err
	}
	exe := filepath.Join(installDir(st.Env), "foxsync.exe")
	_, serr := os.Stat(exe)
	s := setup.Situation{Installed: serr == nil, Broken: brokenOwn(st.Env), Policy: setup.PolicyServer(), Link: fromLink, MSI: setup.InstallerServer(),
		FileName: setup.ServerFromFileName(filepath.Base(exePath)), Elevated: platform.Elevated()}
	if cfg.DeviceID != "" {
		s.Connected = cfg.Server
	}
	if !platform.Starter(exePath) {
		s.Broken = "" // the setup file installs again whatever is there
	}
	older := ""
	return setup.Show(setup.NewWindow(s), setup.Actions{
		Install: func(ctx context.Context, origin string, log func(string)) error {
			r, err := install(ctx, st, origin, log, older == origin)
			if err != nil {
				var o *setup.OlderError
				if errors.As(err, &o) {
					older = origin
				}
				return err
			}
			return openInstalled(ctx, r, origin, true, io.Discard)
		},
		Open: func() error { return setupStart(platform.BackgroundExe(exe), "gui") },
	})
}

// showSetup runs the window with actions of its own.
func showSetup(w setup.Window, a setup.Actions) error { return setup.Show(w, a) }
