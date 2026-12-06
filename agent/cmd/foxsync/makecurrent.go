package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"foxsync/internal/engine"
)

// confirmTyped asks for a typed "yes" on a terminal; off a terminal it refuses unless --yes was given.
func confirmTyped(in io.Reader, out io.Writer, yes bool, question, flagHint string) error {
	if yes {
		return nil
	}
	f, ok := in.(*os.File)
	if !ok || !isTTY(f) {
		return usageErr("%s; add --yes to do it", flagHint)
	}
	fmt.Fprintf(out, "%s Type yes: ", question)
	var ans string
	_, _ = fmt.Fscanln(in, &ans)
	if strings.TrimSpace(ans) != "yes" {
		return errors.New("not confirmed; nothing was changed")
	}
	return nil
}

// foxsync use-local <profile> [--yes]
func cmdUseLocal(ctx context.Context, e *engine.Engine, args []string, in io.Reader, out io.Writer) error {
	fs := flag.NewFlagSet("use-local", flag.ContinueOnError)
	yes := fs.Bool("yes", false, "do it without asking")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return usageErr("usage: foxsync use-local <local-profile> [--yes]")
	}
	if err := confirmTyped(in, out, *yes,
		fmt.Sprintf("Make this computer's copy of %q the current version on the server? Changes other computers made since this one last synced are not merged in (they stay in the history).", pos[0]),
		"this replaces the server's current version of the profile with this computer's copy"); err != nil {
		return err
	}
	rs, err := e.UseLocal(ctx, pos[0])
	for _, r := range rs {
		fmt.Fprintf(out, "%-9s now %s (this computer's copy; was %s, still in the history)\n", r.Layer, r.Snapshot, orDash(r.Replaced))
	}
	return err
}

// foxsync make-current <logical-profile-id> --layer common|firefox|waterfox --snapshot <id> [--yes]
func cmdMakeCurrent(ctx context.Context, e *engine.Engine, args []string, in io.Reader, out io.Writer) error {
	fs := flag.NewFlagSet("make-current", flag.ContinueOnError)
	layer := fs.String("layer", "common", "common, firefox or waterfox")
	snap := fs.String("snapshot", "", "the snapshot id to make current (see the profile's history in the GUI)")
	yes := fs.Bool("yes", false, "do it without asking")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 || *snap == "" {
		return usageErr("usage: foxsync make-current <synced-profile-id> --layer common|firefox|waterfox --snapshot <id> [--yes]")
	}
	if err := confirmTyped(in, out, *yes,
		fmt.Sprintf("Make snapshot %s the current %s version? Every computer applies it on its next sync.", *snap, *layer),
		"this makes an older version the current one on every computer"); err != nil {
		return err
	}
	r, err := e.MakeCurrent(ctx, pos[0], *layer, *snap)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "%s: %s is current again, as new snapshot %s (was %s, still in the history)\n", r.Layer, r.FromSource, r.Snapshot, orDash(r.Replaced))
	return nil
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
