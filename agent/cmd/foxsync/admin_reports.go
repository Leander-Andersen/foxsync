package main

import (
	"context"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"foxsync/internal/engine"
	"foxsync/internal/textsafe"
)

var reportAdminCommands = []adminCommand{{
	name: "reports",
	help: "reports [NUMBER] [--json]: the problem reports people sent, or one of them",
	run: func(ctx context.Context, e *engine.Engine, args []string, out io.Writer) error {
		asJSON := false
		var rest []string
		for _, a := range args {
			if a == "--json" || a == "-json" {
				asJSON = true
			} else {
				rest = append(rest, a)
			}
		}
		if len(rest) > 1 || len(rest) == 1 && strings.HasPrefix(rest[0], "-") {
			return usageErr("usage: foxsync admin reports [NUMBER] [--json]")
		}
		if len(rest) == 1 {
			row, body, err := e.API.AdminReport(ctx, strings.ToUpper(rest[0]))
			if err != nil {
				return err
			}
			if !asJSON {
				state := "open"
				if row.Done {
					state = "done"
				}
				fmt.Fprintf(out, "Report %s (%s), %s, from %s on %s\n", row.Number, state, time.UnixMilli(row.At).Format("2006-01-02 15:04"),
					textsafe.Clean(row.Account), textsafe.Clean(row.Device))
			}
			// what people and their computers wrote: no control characters reach the terminal
			for _, l := range strings.Split(body, "\n") {
				fmt.Fprintln(out, textsafe.Clean(l))
			}
			return nil
		}
		rows, err := e.API.AdminReports(ctx)
		if err != nil {
			return err
		}
		if asJSON {
			return printJSON(out, rows)
		}
		if len(rows) == 0 {
			fmt.Fprintln(out, "No problem reports.")
			return nil
		}
		w := tabwriter.NewWriter(out, 2, 4, 2, ' ', 0)
		fmt.Fprintln(w, "NUMBER\tWHEN\tSTATE\tACCOUNT\tCOMPUTER\tVERSION\tWHAT WENT WRONG")
		for _, r := range rows {
			state := "open"
			if r.Done {
				state = "done"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.Number, time.UnixMilli(r.At).Format("2006-01-02 15:04"), state,
				textsafe.Clean(r.Account), textsafe.Clean(r.Device), textsafe.Clean(r.Version), textsafe.Clean(r.Words))
		}
		return w.Flush()
	},
}}
