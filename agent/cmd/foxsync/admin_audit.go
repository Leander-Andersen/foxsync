package main

// foxsync admin audit: the audit log, with the filters of the website.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"foxsync/internal/engine"
)

var auditAdminCommands = []adminCommand{
	{name: "audit", help: "search the audit log: foxsync admin audit [words] [--action a,b] [--person x] [--since 7d]", run: cmdAdminAudit},
}

// since reads "7d", "24h" or "90m".
func since(s string) (time.Duration, error) {
	if days, ok := strings.CutSuffix(s, "d"); ok {
		if n, err := strconv.Atoi(days); err == nil && n > 0 && n <= 36500 {
			return time.Duration(n) * 24 * time.Hour, nil
		}
	} else if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return d, nil
	}
	return 0, usageErr("--since needs a time like 7d, 24h or 30m")
}

func cmdAdminAudit(ctx context.Context, e *engine.Engine, args []string, out io.Writer) error {
	f := newAdminList("audit")
	action := f.fs.String("action", "", "only these actions, separated by commas (see --actions)")
	person := f.fs.String("person", "", "part of a name or address: what they did and what was done to them")
	account := f.fs.String("account", "", "the id of an account: everything about it")
	sinceFlag := f.fs.String("since", "", "only the last 7d, 24h, 30m (default: all time)")
	actions := f.fs.Bool("actions", false, "list the actions --action takes")
	q, err := f.parse(args)
	if err != nil {
		return err
	}
	if *actions {
		return printAuditActions(ctx, e, out, *f.json)
	}
	for k, v := range map[string]string{"action": *action, "person": *person, "account": *account} {
		if v != "" {
			q.Set(k, v)
		}
	}
	if *sinceFlag != "" {
		d, err := since(*sinceFlag)
		if err != nil {
			return err
		}
		q.Set("from", strconv.FormatInt(time.Now().Add(-d).UnixMilli(), 10))
	}
	p, err := readAdminList(ctx, e, "audit", "entries", "next_before", "before", q, *f.all)
	if err != nil {
		return err
	}
	if *f.json {
		return p.printJSON(out, "entries")
	}
	rows, err := decodeRows[struct {
		At            *int64          `json:"at"`
		Actor         string          `json:"actor_email"`
		ActorName     string          `json:"actor_name"`
		Action        string          `json:"action"`
		Label         string          `json:"label"`
		Target        string          `json:"target"`
		TargetName    string          `json:"target_name"`
		TargetAccount string          `json:"target_account_name"`
		Detail        json.RawMessage `json:"detail"`
	}](p.Rows)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	if len(rows) > 0 {
		fmt.Fprintln(tw, "TIME\tWHO\tWHAT\tABOUT")
	}
	for _, r := range rows {
		who := r.Actor
		if r.ActorName != "" {
			who = "computer " + r.ActorName
		}
		about := r.Target
		if r.TargetName != "" {
			about = r.TargetName
			if r.TargetAccount != "" && r.TargetAccount != r.TargetName {
				about += " (" + r.TargetAccount + ")"
			}
		}
		what := r.Label
		if what == "" {
			what = r.Action
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", when(r.At), printable(who), printable(what), printable(about))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	p.footer(out, "line", "lines")
	if len(rows) > 0 {
		fmt.Fprintln(out, "--json shows the details of each line")
	}
	return nil
}

func printAuditActions(ctx context.Context, e *engine.Engine, out io.Writer, asJSON bool) error {
	raw, err := e.API.AdminList(ctx, "audit/actions", nil)
	if err != nil {
		return explainAdminListErr(err)
	}
	if asJSON {
		fmt.Fprintln(out, string(raw))
		return nil
	}
	var list struct {
		Areas []struct {
			ID    string `json:"id"`
			Label string `json:"label"`
		} `json:"areas"`
		Actions []struct {
			Action string `json:"action"`
			Area   string `json:"area"`
			Label  string `json:"label"`
		} `json:"actions"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return fmt.Errorf("malformed server response: %w", err)
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	for _, area := range list.Areas {
		fmt.Fprintf(tw, "%s\n", printable(area.Label))
		for _, a := range list.Actions {
			if a.Area == area.ID {
				fmt.Fprintf(tw, "  %s\t%s\n", printable(a.Action), printable(a.Label))
			}
		}
	}
	return tw.Flush()
}
