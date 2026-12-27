//go:build windows

package main

import (
	"context"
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
	s := setup.Situation{Installed: serr == nil, Policy: setup.PolicyServer(), Link: fromLink, MSI: setup.InstallerServer(),
		FileName: setup.ServerFromFileName(filepath.Base(exePath)), Elevated: platform.Elevated()}
	if cfg.DeviceID != "" {
		s.Connected = cfg.Server
	}
	return setup.Show(setup.NewWindow(s), setup.Actions{
		Install: func(ctx context.Context, origin string, log func(string)) error {
			r, err := install(ctx, st, origin, log)
			if err != nil {
				return err
			}
			openInstalled(ctx, r.Exe, origin, io.Discard)
			return nil
		},
		Open: func() error { return setupStart(platform.BackgroundExe(exe), "gui") },
	})
}
