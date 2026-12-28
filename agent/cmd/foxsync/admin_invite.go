package main

// foxsync admin invite and foxsync admin invites. A file from a user directory is read on the website only: its preview
// needs choices, and a second reader of such files would drift.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/engine"
	"foxsync/internal/textsafe"
)

var inviteAdminCommands = []adminCommand{
	{name: "invite", help: "invite people: foxsync admin invite <address>... (they get an account at their first sign-in)", run: cmdAdminInvite},
	{name: "invites", help: "list and search the invitations", run: cmdAdminInvites},
}

// inviteStdin is where --stdin and the answer to a question are read from.
var inviteStdin io.Reader = os.Stdin

// inviteCanAsk: whether somebody is there to answer.
var inviteCanAsk = func() bool {
	f, ok := inviteStdin.(*os.File)
	return ok && isTTY(f)
}

const (
	invitePerCall = 100
	inviteMost    = 10000
)

var inviteStates = []string{"waiting", "sent", "no_mail", "failed", "used", "withdrawn", "expired", "unmailed"}

// inviteWords reads the flags and returns the other words.
func inviteWords(fs *flag.FlagSet, args []string) ([]string, error) {
	words, err := parse(fs, args)
	var ee *exitError
	if errors.As(err, &ee) && ee.code == 0 {
		var b strings.Builder
		fmt.Fprintf(&b, "flags of foxsync %s:\n", fs.Name())
		fs.SetOutput(&b)
		fs.PrintDefaults()
		return nil, &exitError{0, strings.TrimRight(b.String(), "\n")}
	}
	return words, err
}

func explainInviteErr(err error) error {
	var ae *api.APIError
	if errors.As(err, &ae) {
		switch {
		case ae.Code == "forbidden":
			return errors.New("this computer's account is not an administrator's; use a computer of an administrator's account, or the website (Admin)")
		case ae.Status == 404:
			return errors.New("the server is too old for this command (it needs foxsync 0.13); use the website (Admin)")
		case ae.Code == "invalid_query":
			return errors.New("the search is too long (100 characters at most)")
		}
	}
	return err
}

var inviteResultText = map[string]string{
	"added":       "invited",
	"approved":    "had asked for access: approved now",
	"exists":      "already invited",
	"has_account": "already has an account",
	"invalid":     "not a usable address",
	"conflict":    "not invited: an address is somebody else's; see Admin on the website",
	"denied":      "not invited: a request for access from this address was refused before",
}

func cmdAdminInvite(ctx context.Context, e *engine.Engine, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("admin invite", flag.ContinueOnError)
	name := fs.String("name", "", "the person's name (one address only)")
	noMail := fs.Bool("no-mail", false, "do not send the invitation mail")
	stdin := fs.Bool("stdin", false, "read addresses from standard input, one a line")
	asJSON := fs.Bool("json", false, "print JSON")
	refused := fs.Bool("refused-too", false, "invite also those whose request for access was refused before")
	addresses, err := inviteWords(fs, args)
	if err != nil {
		return err
	}
	if *stdin {
		s := bufio.NewScanner(inviteStdin)
		for s.Scan() {
			if a := strings.TrimSpace(s.Text()); a != "" {
				addresses = append(addresses, a)
			}
			if len(addresses) > inviteMost {
				break
			}
		}
		if err := s.Err(); err != nil {
			return fmt.Errorf("cannot read the addresses: %w", err)
		}
	}
	switch {
	case len(addresses) == 0:
		return usageErr("whom? foxsync admin invite <address>... or --stdin")
	case len(addresses) > inviteMost:
		return usageErr("at most %d addresses at once", inviteMost)
	case *name != "" && len(addresses) != 1:
		return usageErr("--name needs exactly one address")
	}

	all := []api.InviteResult{}
	for part := range slices.Chunk(addresses, invitePerCall) {
		people := make([]api.Person, len(part))
		for i, a := range part {
			people[i] = api.Person{Email: textsafe.Cut(a, 320), Name: *name, InviteRefused: *refused}
		}
		res, err := e.API.AdminInvite(ctx, people, !*noMail)
		if err != nil {
			if len(all) > 0 {
				fmt.Fprintf(out, "%d of %d addresses were handled before this failed. Running the command again is safe.\n", len(all), len(addresses))
			}
			return explainInviteErr(err)
		}
		all = append(all, res...)
	}

	// somebody at a terminal is asked about each one that was refused before
	if !*stdin && !*asJSON && inviteCanAsk() {
		in := bufio.NewReader(inviteStdin)
		for i, r := range all {
			if r.Result != "denied" {
				continue
			}
			fmt.Fprintf(out, "%s asked for access before and was refused. Invite anyway? Type yes: ", textsafe.Clean(r.Denied))
			if ans, _ := in.ReadString('\n'); strings.TrimSpace(ans) != "yes" {
				continue
			}
			res, err := e.API.AdminInvite(ctx, []api.Person{{Email: r.Email, Name: *name, InviteRefused: true}}, !*noMail)
			if err != nil {
				return explainInviteErr(err)
			}
			if len(res) == 1 {
				all[i] = res[0]
			}
		}
	}

	invalid, added, conflicts, denied := 0, 0, 0, 0
	for _, r := range all {
		switch r.Result {
		case "invalid":
			invalid++
		case "added":
			added++
		case "conflict":
			conflicts++
		case "denied":
			denied++
		}
	}
	if *asJSON {
		b, err := json.MarshalIndent(map[string]any{"results": all}, "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintln(out, string(b))
	} else {
		for _, r := range all {
			what := inviteResultText[r.Result]
			if what == "" {
				what = r.Result
			}
			switch {
			case r.Result == "conflict" && r.Account != "":
				what = fmt.Sprintf("not invited: an address is used by the account %q (%s)", r.Account, r.With)
			case r.Result == "conflict":
				what = fmt.Sprintf("not invited: an address belongs to somebody else who is invited (%s)", r.With)
			case r.Result == "denied":
				what += " (--refused-too invites anyway)"
			}
			fmt.Fprintf(out, "%s: %s\n", textsafe.Clean(r.Email), textsafe.Clean(what))
		}
		if added > 0 {
			inviteAfterword(ctx, e, out, !*noMail)
		}
	}
	switch {
	case conflicts+denied > 0:
		return fmt.Errorf("%d of %d addresses were not invited", invalid+conflicts+denied, len(all))
	case invalid > 0:
		return fmt.Errorf("%d of %d addresses could not be used", invalid, len(all))
	}
	return nil
}

// inviteAfterword says what the server does next, or what is left to do by hand.
func inviteAfterword(ctx context.Context, e *engine.Engine, out io.Writer, wantMail bool) {
	p, err := e.API.AdminInvites(ctx, url.Values{"limit": {"1"}})
	if err != nil {
		return
	}
	site := strings.TrimRight(e.Cfg.Server, "/") + "/app/"
	if !p.List.Configured {
		fmt.Fprintln(out, "This server cannot add people to the Cloudflare login list. Add the addresses there yourself.")
	}
	switch {
	case wantMail && p.MailReady:
		fmt.Fprintln(out, "The server sends the mails; this takes some minutes.")
	case wantMail:
		fmt.Fprintf(out, "No mail is sent: mail is not set up on this server. Tell them to open %s and sign in with the invited address.\n", site)
	default:
		fmt.Fprintf(out, "Tell them to open %s and sign in with the invited address.\n", site)
	}
}

// loginListLine is the state of the Cloudflare login list, to read only: it is connected on the website.
func loginListLine(p *api.InvitePage) string {
	l := p.List
	switch {
	case l.Locked == "secrets_invalid":
		return "Login list: the Worker secrets are set, but CF_ACCOUNT_ID or CF_LIST_ID is not an id."
	case l.Locked != "":
		return "Login list: the stored token cannot be opened. Connect again on the website (Admin, Invitations)."
	case !l.Configured:
		return "Login list: not connected. It is connected on the website (Admin, Invitations)."
	}
	s := "Login list: connected"
	if l.Name != "" {
		s += " to " + textsafe.Clean(l.Name)
	}
	switch l.Source {
	case "secrets":
		s += " (Worker secrets)"
	case "page":
		s += " (on the website)"
	}
	if l.Used != nil && l.Max > 0 {
		s += fmt.Sprintf(", %d of %d places used", *l.Used, l.Max)
	}
	if l.ExpiresAt > 0 {
		s += ", token ends " + time.UnixMilli(l.ExpiresAt).Format("2006-01-02")
	}
	if l.LastError != "" {
		s += ". Last error: " + strings.ReplaceAll(textsafe.Clean(l.LastError), "_", " ")
	}
	return s + "."
}

func cmdAdminInvites(ctx context.Context, e *engine.Engine, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("admin invites", flag.ContinueOnError)
	state := fs.String("state", "", strings.Join(inviteStates, ", "))
	limit := fs.Int("limit", 50, "how many to show (1 to 200)")
	all := fs.Bool("all", false, "show every one, however many")
	asJSON := fs.Bool("json", false, "print JSON")
	words, err := inviteWords(fs, args)
	if err != nil {
		return err
	}
	if *limit < 1 || *limit > 200 {
		return usageErr("--limit needs a number from 1 to 200")
	}
	if *state != "" && !slices.Contains(inviteStates, *state) {
		return usageErr("--state needs one of: %s", strings.Join(inviteStates, ", "))
	}
	q := url.Values{"limit": {strconv.Itoa(*limit)}}
	if *all {
		q.Set("limit", "200")
	}
	if s := strings.Join(words, " "); s != "" {
		q.Set("q", s)
	}
	if *state != "" {
		q.Set("state", *state)
	}
	rows := []api.Invite{}
	total := 0
	var first *api.InvitePage
	for {
		p, err := e.API.AdminInvites(ctx, q)
		if err != nil {
			return explainInviteErr(err)
		}
		if len(rows) == 0 {
			total = p.Total
			first = p
		}
		rows = append(rows, p.Invites...)
		if !*all || p.NextCursor == "" || p.NextCursor == q.Get("cursor") {
			break
		}
		q.Set("cursor", p.NextCursor)
	}
	if *asJSON {
		b, err := json.MarshalIndent(map[string]any{"invites": rows, "total": total, "list": first.List}, "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintln(out, string(b))
		return nil
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	if len(rows) > 0 {
		fmt.Fprintln(tw, "EMAIL\tNAME\tSTATE\tINVITED\tVALID UNTIL")
	}
	day := func(ms int64) string { return time.UnixMilli(ms).Format("2006-01-02") }
	for _, i := range rows {
		st := strings.ReplaceAll(i.State, "_", " ")
		if i.State == "used" {
			st = "has an account"
		}
		if i.State == "failed" {
			st += " (" + i.MailError + ")"
		}
		if i.ListPending {
			st += ", not on the login list yet"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", textsafe.Clean(i.Email), textsafe.Clean(i.Name), textsafe.Clean(st), day(i.CreatedAt), day(i.ExpiresAt))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if total > len(rows) {
		fmt.Fprintf(out, "%d of %d invitations (--all shows every one)\n", len(rows), total)
	} else {
		fmt.Fprintf(out, "%d invitations\n", len(rows))
	}
	fmt.Fprintln(out, loginListLine(first))
	return nil
}
