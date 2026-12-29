package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"foxsync/internal/report"
	"foxsync/internal/state"
)

const reportUsage = `usage: foxsync report ["what went wrong"] [--when now|hour|14:30] [--about NAME] [--no-names] [--show] [--save FILE]
       foxsync report --send-saved`

// cmdReport is "Report a problem" from a shell (design section 122).
func cmdReport(ctx context.Context, st *state.State, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("report", flag.ContinueOnError)
	when := fs.String("when", "now", "")
	about := fs.String("about", "", "")
	noNames := fs.Bool("no-names", false, "")
	show := fs.Bool("show", false, "")
	save := fs.String("save", "", "")
	saved := fs.Bool("send-saved", false, "")
	words, err := parse(fs, args)
	if err != nil {
		return err
	}
	var body []byte
	if *saved {
		if body = report.Kept(st); body == nil {
			return errors.New("no report is waiting to be sent")
		}
	} else {
		at, err := report.When(*when, time.Now())
		if err != nil {
			return usageErr("--when: %v\n%s", err, reportUsage)
		}
		body, err = report.Build(report.Input{St: st, Exe: exePath, Version: version, Words: strings.Join(words, " "), Happened: at,
			About: *about, OmitNames: *noNames})
		if err != nil {
			return err
		}
	}
	if *show {
		fmt.Fprintf(out, "%s\n", body)
		return nil
	}
	if *save != "" {
		if err := os.WriteFile(*save, body, 0o600); err != nil {
			return err
		}
		fmt.Fprintf(out, "Saved to %s. Nothing was sent.\n", *save)
		return nil
	}
	number, err := report.Send(ctx, st, body)
	if err != nil {
		if kerr := report.Keep(st, body); kerr != nil {
			return errors.Join(err, kerr)
		}
		return fmt.Errorf("the report was not sent: %w\nIt is kept on this computer: send it later with `foxsync report --send-saved`, or write one to a file with --save", err)
	}
	report.Drop(st)
	fmt.Fprintf(out, "Report %s is sent. Quote that number.\nThe server's administrator can read the report, unlike what you sync. `foxsync report --show` shows what one holds.\n", number)
	return nil
}
