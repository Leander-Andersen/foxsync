package main

import (
	"context"
	"flag"
	"fmt"
	"io"

	"foxsync/internal/engine"
)

// foxsync look push <profile> [--browser firefox|waterfox] [--yes]
//
// The explicit "push this look" action: this computer's look of the profile (picker icon and colours, browser theme)
// becomes the look on every computer, whatever other computers changed meanwhile (DESIGN section 50).
func cmdLook(ctx context.Context, e *engine.Engine, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 || args[0] != "push" {
		return usageErr("usage: foxsync look push <profile> [--browser firefox|waterfox] [--yes]")
	}
	fs := flag.NewFlagSet("look push", flag.ContinueOnError)
	br := fs.String("browser", "", "which copy's look: firefox or waterfox (needed when both are linked here)")
	yes := fs.Bool("yes", false, "do it without asking")
	pos, err := parse(fs, args[1:])
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return usageErr("usage: foxsync look push <profile> [--browser firefox|waterfox] [--yes]")
	}
	ms, err := e.LogicalMappings(pos[0])
	if err != nil {
		if ms, err = e.Mappings(pos[0]); err != nil {
			return err
		}
	}
	var pick []int
	for i, m := range ms {
		if *br == "" || m.Family == *br {
			pick = append(pick, i)
		}
	}
	if len(pick) != 1 {
		return usageErr("%q has %d linked copies here; choose one with --browser firefox|waterfox", pos[0], len(pick))
	}
	m := ms[pick[0]]
	if err := confirmTyped(in, out, *yes,
		fmt.Sprintf("Make this computer's look of %q (%s) the look on every computer?", m.LogicalName, m.Family),
		"this replaces the icon and theme other computers use"); err != nil {
		return err
	}
	r, err := e.PushLook(ctx, m)
	if err != nil {
		return err
	}
	switch {
	case r.Already:
		fmt.Fprintln(out, "the synced look already is this computer's look")
	case r.Queued:
		fmt.Fprintf(out, "pushed (new snapshot %s); this copy is open and takes it when the browser closes\n", r.Snapshot)
	default:
		fmt.Fprintf(out, "pushed (new snapshot %s); every computer applies it on its next sync\n", r.Snapshot)
	}
	return nil
}
