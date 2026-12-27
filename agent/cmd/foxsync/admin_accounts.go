package main

// foxsync admin accounts and foxsync admin signups: the administrator's lists, searched and filtered by the server.
// They only read; changes are made on the website. What all the list commands share is here as well.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"foxsync/internal/api"
	"foxsync/internal/engine"
)

var accountAdminCommands = []adminCommand{
	{name: "accounts", help: "list and search the accounts: foxsync admin accounts [words of a name or address]", run: cmdAdminAccounts},
	{name: "signups", help: "list and search the sign-up requests", run: cmdAdminSignups},
}

// adminListFlags are the flags every list has; query holds what goes to the server.
type adminListFlags struct {
	fs    *flag.FlagSet
	limit *int
	all   *bool
	json  *bool
}

func newAdminList(name string) adminListFlags {
	fs := flag.NewFlagSet("admin "+name, flag.ContinueOnError)
	return adminListFlags{
		fs:    fs,
		limit: fs.Int("limit", 50, "how many to show (1 to 200)"),
		all:   fs.Bool("all", false, "show every one, however many"),
		json:  fs.Bool("json", false, "print JSON"),
	}
}

// parse reads the flags; the other words are the search.
func (f adminListFlags) parse(args []string) (url.Values, error) {
	words, err := parse(f.fs, args)
	if err != nil {
		var ee *exitError
		if errors.As(err, &ee) && ee.code == 0 {
			// -h: say what there is (parse keeps the flag package quiet)
			var b strings.Builder
			fmt.Fprintf(&b, "flags of foxsync %s:\n", f.fs.Name())
			f.fs.SetOutput(&b)
			f.fs.PrintDefaults()
			return nil, &exitError{0, strings.TrimRight(b.String(), "\n")}
		}
		return nil, err
	}
	if *f.limit < 1 || *f.limit > 200 {
		return nil, usageErr("--limit needs a number from 1 to 200")
	}
	q := url.Values{}
	if s := strings.Join(words, " "); s != "" {
		q.Set("q", s)
	}
	n := *f.limit
	if *f.all {
		n = 200
	}
	q.Set("limit", strconv.Itoa(n))
	return q, nil
}

// adminPages is a list as read: the rows of every page that was asked for.
type adminPages struct {
	Rows  []json.RawMessage
	Total int
	More  bool // there are rows that were not read
	// TotalMore: the server stopped counting at Total
	TotalMore bool
}

// readAdminList reads the first page of a list, and with all the ones after it. field names the rows in the answer;
// next names the field that continues and param the parameter it goes back in.
func readAdminList(ctx context.Context, e *engine.Engine, name, field, next, param string, q url.Values, all bool) (*adminPages, error) {
	out := &adminPages{Rows: []json.RawMessage{}}
	for {
		raw, err := e.API.AdminList(ctx, name, q)
		if err != nil {
			return nil, explainAdminListErr(err)
		}
		var page map[string]json.RawMessage
		var rows []json.RawMessage
		var after string
		if json.Unmarshal(raw, &page) != nil || json.Unmarshal(page[field], &rows) != nil {
			return nil, errors.New("the server's answer was not understood; is it an older foxsync server?")
		}
		// null and absent leave the zero value
		_ = json.Unmarshal(page[next], &after)
		if len(out.Rows) == 0 {
			_ = json.Unmarshal(page["total"], &out.Total)
			_ = json.Unmarshal(page["total_more"], &out.TotalMore)
		}
		out.Rows = append(out.Rows, rows...)
		out.More = after != ""
		if !all || after == "" || after == q.Get(param) {
			return out, nil
		}
		q.Set(param, after)
	}
}

func (p *adminPages) printJSON(out io.Writer, field string) error {
	b, err := json.MarshalIndent(map[string]any{field: p.Rows, "total": p.Total, "total_more": p.TotalMore, "more": p.More}, "", "  ")
	if err != nil {
		return err
	}
	fmt.Fprintln(out, string(b))
	return nil
}

// footer says how much of the list was shown.
func (p *adminPages) footer(out io.Writer, one, many string) {
	what := many
	if p.Total == 1 && !p.TotalMore {
		what = one
	}
	total := strconv.Itoa(p.Total)
	if p.TotalMore {
		total = "more than " + total
	}
	if !p.More {
		fmt.Fprintf(out, "%d %s\n", len(p.Rows), what)
		return
	}
	fmt.Fprintf(out, "%d of %s %s (--all shows every one)\n", len(p.Rows), total, what)
}

func decodeRows[T any](rows []json.RawMessage) ([]T, error) {
	out := make([]T, len(rows))
	for i, r := range rows {
		if err := json.Unmarshal(r, &out[i]); err != nil {
			return nil, fmt.Errorf("malformed server response: %w", err)
		}
	}
	return out, nil
}

// printable is for text other people wrote (names, addresses): nothing in it may steer the terminal.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if !unicode.IsGraphic(r) {
			return '?'
		}
		return r
	}, s)
}

func when(ms *int64) string {
	if ms == nil || *ms == 0 {
		return "never"
	}
	return time.UnixMilli(*ms).Format("2006-01-02 15:04")
}

func explainAdminListErr(err error) error {
	var ae *api.APIError
	if errors.As(err, &ae) {
		switch {
		case ae.Code == "forbidden":
			return errors.New("this computer's account is not an administrator's; use a computer of an administrator's account, or the website (Admin)")
		case ae.Status == 404:
			return errors.New("the server is too old for this command (it needs foxsync 0.13); use the website (Admin)")
		case ae.Code == "invalid_query":
			return errors.New("the search is too long (100 characters at most)")
		case ae.Code == "invalid_account":
			return errors.New("--account needs the id of an account (foxsync admin accounts --json)")
		case ae.Code == "invalid_action":
			return errors.New("--action needs action names separated by commas (foxsync admin audit --actions)")
		}
	}
	return err
}

func cmdAdminAccounts(ctx context.Context, e *engine.Engine, args []string, out io.Writer) error {
	f := newAdminList("accounts")
	state := f.fs.String("state", "", "only active, disabled or deleting")
	sort := f.fs.String("sort", "name", "name, seen, storage or created")
	q, err := f.parse(args)
	if err != nil {
		return err
	}
	if !slices.Contains([]string{"", "active", "disabled", "deleting"}, *state) {
		return usageErr("--state needs active, disabled or deleting")
	}
	if !slices.Contains([]string{"name", "seen", "storage", "created"}, *sort) {
		return usageErr("--sort needs name, seen, storage or created")
	}
	q.Set("sort", *sort)
	if *state != "" {
		q.Set("state", *state)
	}
	p, err := readAdminList(ctx, e, "accounts", "accounts", "next_cursor", "cursor", q, *f.all)
	if err != nil {
		return err
	}
	if *f.json {
		return p.printJSON(out, "accounts")
	}
	rows, err := decodeRows[struct {
		ID         string   `json:"id"`
		Name       string   `json:"name"`
		Identities []string `json:"identities"`
		Devices    int      `json:"device_count"`
		Profiles   int      `json:"profile_count"`
		Used       int64    `json:"used_bytes"`
		Limit      int64    `json:"limit_bytes"`
		LastSeen   *int64   `json:"last_seen_at"`
		Disabled   *int64   `json:"disabled_at"`
		Deleting   *int64   `json:"deleting_at"`
	}](p.Rows)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	if len(rows) > 0 {
		fmt.Fprintln(tw, "NAME\tEMAIL\tCOMPUTERS\tPROFILES\tSTORAGE\tLAST SEEN\tSTATE\tID")
	}
	for _, a := range rows {
		mail := ""
		if len(a.Identities) > 0 {
			mail = a.Identities[0]
			if n := len(a.Identities) - 1; n > 0 {
				mail += fmt.Sprintf(" +%d", n)
			}
		}
		st := "active"
		switch {
		case a.Deleting != nil:
			st = "being deleted"
		case a.Disabled != nil:
			st = "disabled"
		}
		fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%s of %s\t%s\t%s\t%s\n", printable(a.Name), printable(mail), a.Devices, a.Profiles,
			api.FormatBytes(a.Used), api.FormatBytes(a.Limit), when(a.LastSeen), st, printable(a.ID))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	p.footer(out, "account", "accounts")
	return nil
}

func cmdAdminSignups(ctx context.Context, e *engine.Engine, args []string, out io.Writer) error {
	f := newAdminList("signups")
	status := f.fs.String("status", "pending", "pending, approved, denied or all")
	q, err := f.parse(args)
	if err != nil {
		return err
	}
	if !slices.Contains([]string{"pending", "approved", "denied", "all"}, *status) {
		return usageErr("--status needs pending, approved, denied or all")
	}
	q.Set("status", *status)
	p, err := readAdminList(ctx, e, "signups", "signups", "next_cursor", "cursor", q, *f.all)
	if err != nil {
		return err
	}
	if *f.json {
		return p.printJSON(out, "signups")
	}
	rows, err := decodeRows[struct {
		Email   string `json:"email"`
		Status  string `json:"status"`
		Created *int64 `json:"created_at"`
		By      string `json:"decided_by"`
	}](p.Rows)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	if len(rows) > 0 {
		fmt.Fprintln(tw, "EMAIL\tASKED\tSTATUS\tDECIDED BY")
	}
	for _, s := range rows {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", printable(s.Email), when(s.Created), printable(s.Status), printable(s.By))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	p.footer(out, "request", "requests")
	return nil
}
