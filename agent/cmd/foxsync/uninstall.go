package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"foxsync/internal/engine"
	"foxsync/internal/localui"
	"foxsync/internal/platform"
	"foxsync/internal/state"
	"foxsync/internal/uninstall"
)

var errStarter = errors.New("this foxsync is installed for the whole computer; it is updated and removed there (apt, or Apps in Windows)")

// foxsync uninstall [--forget] [--yes] [--dry-run]; --window (Windows Settings > Apps) opens the page that does it.
func cmdUninstall(ctx context.Context, st *state.State, args []string, in io.Reader, out io.Writer) error {
	fs := flag.NewFlagSet("uninstall", flag.ContinueOnError)
	forget := fs.Bool("forget", false, "also remove this computer from the account and delete its settings, keys, backups and trash")
	yes := fs.Bool("yes", false, "do it without asking")
	dry := fs.Bool("dry-run", false, "show what would be done")
	window := fs.Bool("window", false, "open the uninstall page in a browser")
	if pos, err := parse(fs, args); err != nil {
		return err
	} else if len(pos) > 0 {
		return usageErr("uninstall takes no arguments")
	}
	if platform.Starter(exePath) {
		return errStarter
	}
	if *window {
		if _, err := localui.EnsureServer(ctx, st, exePath); err != nil {
			return err
		}
		url, err := localui.LaunchURL(ctx, st, "/uninstall")
		if err != nil {
			return err
		}
		if !localui.OpenBrowser(url) {
			fmt.Fprintln(out, url)
		}
		return nil
	}
	only := *forget && engine.OnlyComputerWithKey(ctx, st)
	if only {
		fmt.Fprintln(out, "This may be the only computer with your key. Without your recovery key, nobody can open your synced")
		fmt.Fprintln(out, "profiles after this. Save it first: foxsync recovery-key")
	}
	if !*dry {
		q := "Remove foxsync from this computer? Your browser profiles stay; so do its settings and encryption key."
		if *forget {
			q = "Remove foxsync from this computer and from your account, with its settings, encryption key, backups and trash?\n" +
				"Your browser profiles stay. If no other computer has the key, you need the recovery key to read your synced data again\n" +
				"(show it with: foxsync recovery-key)."
		}
		if err := confirmTyped(in, out, *yes, q, "this removes foxsync from this computer"); err != nil {
			return err
		}
	}
	r, err := uninstall.Run(ctx, st, uninstall.Options{Exe: exePath, Forget: *forget, DryRun: *dry,
		StopPage: func() { localui.StopRunning(st) }, Log: func(l string) { fmt.Fprintln(out, l) }})
	for _, n := range r.Notes {
		fmt.Fprintln(out, "note:", n)
	}
	if err != nil {
		return err
	}
	if *dry {
		fmt.Fprintln(out, "nothing was changed (--dry-run)")
		return nil
	}
	fmt.Fprintln(out, "foxsync is removed. Your browser profiles were not touched.")
	return nil
}
