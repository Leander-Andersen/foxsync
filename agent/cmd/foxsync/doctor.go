package main

import (
	"context"
	"encoding/json"
	"flag"
	"io"
	"os/signal"
	"syscall"

	"foxsync/internal/doctor"
	"foxsync/internal/state"
)

// foxsync doctor [--json] [--profile X]
//
// Is foxsync on this computer syncing correctly, and if not, why and what to do? The checks live in internal/doctor
// (read-only, locally and on the server); this only prints them. Exit status: 0 everything passes, 1 warnings only,
// 2 something failed.
func cmdDoctor(ctx context.Context, st *state.State, args []string, out, errw io.Writer) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "machine-readable output (schema_version 1)")
	prof := fs.String("profile", "", "only this profile (name, synced id or local folder)")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return usageErr("usage: foxsync doctor [--json] [--profile <profile>]")
	}
	// a closed terminal is treated like Ctrl-C: the sign-in that is under way still finishes and is saved
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGHUP)
	defer stop()
	if cfg, err := st.LoadConfig(); err == nil && cfg.DeviceID != "" {
		ensureMenu(st, errw) // safe to repair, so it is done and said
	}
	rep := doctor.Run(ctx, &doctor.Env{St: st, Version: version, Progress: errw}, doctor.Options{Profile: *prof})
	if *asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false) // "<address>" stays readable in a fix hint, and the field scripts read the lines as they are
		if err := enc.Encode(rep); err != nil {
			return err
		}
	} else {
		doctor.Render(out, rep)
	}
	if rep.ExitCode != 0 {
		return &exitError{rep.ExitCode, ""}
	}
	return nil
}
