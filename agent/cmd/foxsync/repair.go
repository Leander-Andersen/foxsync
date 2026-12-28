package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"runtime"

	"foxsync/internal/health"
	"foxsync/internal/platform"
	"foxsync/internal/state"
)

func healthEnv(st *state.State) health.Env {
	return health.Env{St: st, Exe: exePath, Version: version}
}

// printHealth is the health check in words: one line when all is well, the reasons first when not.
func printHealth(out io.Writer, rep health.Report) {
	if len(rep.Problems) == 1 && rep.Problems[0].Why == health.SwitchedOff { // the person's own doing: no fault
		fmt.Fprintln(out, rep.Problems[0].Text)
		fmt.Fprintln(out, "  To turn it on: foxsync install-service")
		return
	}
	switch rep.Level {
	case health.OK:
		fmt.Fprintln(out, "foxsync on this computer works.")
		return
	case health.Broken:
		fmt.Fprintln(out, "foxsync on this computer is BROKEN:")
	default:
		fmt.Fprintln(out, "foxsync on this computer needs attention:")
	}
	repair := false
	for _, p := range rep.Problems {
		fmt.Fprintf(out, "  %s %s\n", p.Text, p.Fix)
		repair = repair || p.Action == health.ActRepair
	}
	if repair {
		fmt.Fprintln(out, "  Command: foxsync repair")
	}
}

// foxsync repair: the same as the Repair button.
func cmdRepair(ctx context.Context, st *state.State, args []string, out io.Writer) error {
	if platform.Starter(exePath) {
		return errStarter
	}
	fs := flag.NewFlagSet("repair", flag.ContinueOnError)
	window := new(bool)
	if runtime.GOOS != "windows" {
		window = fs.Bool("window", false, "show it in a window")
	}
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return usageErr("usage: foxsync repair")
	}
	if runtime.GOOS != "windows" {
		return repairCommand(ctx, st, exePath, *window, out)
	}
	restoreChannel(st)
	rep, err := health.Repair(ctx, healthEnv(st), func(s string) { fmt.Fprintln(out, s) })
	if err != nil && rep.Level == "" {
		return err
	}
	printHealth(out, rep)
	if err != nil {
		return err
	}
	if rep.Level == health.Broken {
		return &exitError{2, ""}
	}
	return nil
}
