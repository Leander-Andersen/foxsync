package main

// foxsync admin devices: every computer on the server, revoking, blocking and unblocking (design section 99).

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

var deviceAdminCommands = []adminCommand{
	{name: "devices", help: "every computer: list, show, revoke, block, unblock (foxsync admin devices -h)", run: cmdAdminDevices},
}

// adminAnswers is where typed confirmations are read from.
var adminAnswers io.Reader = os.Stdin

const adminDevicesUsage = `usage: foxsync admin devices [--search words] [--state connected|revoked|blocked|stale] [--limit n] [--all] [--json]
       foxsync admin devices show <id> [--json]
       foxsync admin devices revoke <id> [--yes]
       foxsync admin devices block <id> [--also <id>]... [--reason text] [--yes]
       foxsync admin devices unblock <id> [--yes]`

type idList []string

func (l *idList) String() string     { return strings.Join(*l, ",") }
func (l *idList) Set(v string) error { *l = append(*l, v); return nil }

func cmdAdminDevices(ctx context.Context, e *engine.Engine, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("admin devices", flag.ContinueOnError)
	search := fs.String("search", "", "words of a computer's name, a person's name or an address")
	state := fs.String("state", "", "connected, revoked, blocked or stale")
	limit := fs.Int("limit", 50, "how many to show (1 to 200)")
	all := fs.Bool("all", false, "show every one")
	asJSON := fs.Bool("json", false, "print JSON")
	yes := fs.Bool("yes", false, "do not ask")
	reason := fs.String("reason", "", "why (only administrators see it)")
	var also idList
	fs.Var(&also, "also", "another computer with the same hardware to block with it")
	words, err := parse(fs, args)
	if err != nil {
		var ee *exitError
		if errors.As(err, &ee) && ee.code == 0 {
			return &exitError{0, adminDevicesUsage}
		}
		return err
	}
	if len(words) == 0 {
		if *limit < 1 || *limit > 200 {
			return usageErr("--limit needs a number from 1 to 200")
		}
		return listAdminDevices(ctx, e, *search, *state, *limit, *all, *asJSON, out)
	}
	if len(words) != 2 || !slices.Contains([]string{"show", "revoke", "block", "unblock"}, words[0]) {
		return usageErr("%s", adminDevicesUsage)
	}
	action, id := words[0], words[1]
	d, err := e.API.AdminDevice(ctx, id)
	if err != nil {
		return explainDeviceErr(err)
	}
	name := textsafe.Clean(d.Name)
	switch action {
	case "show":
		if *asJSON {
			return printJSON(out, d)
		}
		showAdminDevice(out, d)
		return nil
	case "revoke":
		if err := confirmDevice(out, *yes, name, fmt.Sprintf("Revoke %s of %s? It is disconnected now and may ask to connect again.", name, textsafe.Clean(d.Account.Name))); err != nil {
			return err
		}
		if err := e.API.AdminRevokeDevice(ctx, id); err != nil {
			return explainDeviceErr(err)
		}
		fmt.Fprintf(out, "%s was revoked.\n", name)
	case "block":
		if err := blockableErr(d.Blockable); err != nil {
			return err
		}
		showAdminDevice(out, d)
		fmt.Fprintln(out, "\nA blocked computer is disconnected now and refused when it asks to connect again, to any account.")
		fmt.Fprintln(out, "Its browser profiles stay on it. Somebody with enough skill, or an older foxsync, gets around a block;")
		fmt.Fprintln(out, "the lock that counts is that every new computer needs approval.")
		if len(also) > 0 {
			fmt.Fprintf(out, "Blocked with it: %s\n", strings.Join(also, ", "))
		}
		if err := confirmDevice(out, *yes, name, fmt.Sprintf("Block %s?", name)); err != nil {
			return err
		}
		if err := e.API.AdminBlockDevice(ctx, id, *reason, also); err != nil {
			return explainDeviceErr(err)
		}
		fmt.Fprintf(out, "%s is blocked.\n", name)
	case "unblock":
		if err := confirmDevice(out, *yes, name, fmt.Sprintf("Unblock %s? It may then ask to connect again.", name)); err != nil {
			return err
		}
		still, err := e.API.AdminUnblockDevice(ctx, id)
		if err != nil {
			return explainDeviceErr(err)
		}
		fmt.Fprintf(out, "%s is no longer blocked. It stays disconnected until it is connected and approved again.\n", name)
		if len(still) > 0 {
			fmt.Fprintf(out, "It is still refused, by the block of: %s\n", textsafe.Clean(strings.Join(still, ", ")))
		}
	}
	return nil
}

// confirmDevice asks for the computer's name, unless --yes.
func confirmDevice(out io.Writer, yes bool, name, question string) error {
	if yes {
		return nil
	}
	fmt.Fprintf(out, "%s\nType the computer's name to confirm: ", question)
	line, _ := bufio.NewReader(adminAnswers).ReadString('\n')
	if strings.TrimSpace(line) != name {
		return errors.New("not confirmed; nothing was done (--yes skips the question)")
	}
	return nil
}

func printJSON(out io.Writer, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	fmt.Fprintln(out, string(b))
	return nil
}

func listAdminDevices(ctx context.Context, e *engine.Engine, search, state string, limit int, all, asJSON bool, out io.Writer) error {
	q := url.Values{}
	if search != "" {
		q.Set("q", search)
	}
	if state != "" {
		q.Set("state", state)
	}
	if all {
		limit = 200
	}
	q.Set("limit", strconv.Itoa(limit))
	rows := []api.AdminDevice{}
	total, more := 0, false
	for {
		page, err := e.API.AdminDevices(ctx, q)
		if err != nil {
			return explainDeviceErr(err)
		}
		rows = append(rows, page.Devices...)
		total = page.Total
		more = page.NextCursor != nil
		if !all || !more || *page.NextCursor == q.Get("cursor") {
			break
		}
		q.Set("cursor", *page.NextCursor)
	}
	if asJSON {
		return printJSON(out, map[string]any{"devices": rows, "total": total, "more": more})
	}
	w := tabwriter.NewWriter(out, 2, 4, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tCOMPUTER\tPERSON\tVERSION\tLAST SEEN\tSTATE\tHARDWARE ID")
	for _, d := range rows {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", d.ID, textsafe.Clean(d.Name), textsafe.Clean(d.Account.Name), adminVersion(d), adminDay(d.LastSeenAt), adminState(d), d.Hardware)
	}
	w.Flush()
	if more {
		fmt.Fprintf(out, "%d of %d computers (--all shows every one)\n", len(rows), total)
	} else {
		fmt.Fprintf(out, "%d computers\n", len(rows))
	}
	return nil
}

func showAdminDevice(out io.Writer, d *api.AdminDeviceDetail) {
	fmt.Fprintf(out, "%s (%s)\n  person:      %s %s\n  version:     %s\n  last seen:   %s\n  state:       %s\n", textsafe.Clean(d.Name), d.ID,
		textsafe.Clean(d.Account.Name), textsafe.Clean(strings.Join(d.Account.Emails, ", ")), adminVersion(d.AdminDevice), adminDay(d.LastSeenAt), adminState(d.AdminDevice))
	fmt.Fprintf(out, "  hardware id: %d network card(s), %d disk(s), %d mainboard(s)\n", d.Parts["nic"], d.Parts["disk"], d.Parts["board"])
	if d.Block != nil && d.Block.Reason != nil {
		fmt.Fprintf(out, "  blocked:     %s (by %s)\n", textsafe.Clean(*d.Block.Reason), textsafe.Clean(d.Block.By))
	}
	if d.MatchesBlock && !d.Blocked {
		fmt.Fprintln(out, "  Same hardware as a blocked computer.")
	}
	if len(d.Same) > 0 {
		fmt.Fprintln(out, "Same hardware:")
		for _, s := range d.Same {
			note := ""
			if !s.Match {
				note = " (possibly the same; a block of the one does not refuse the other)"
			}
			fmt.Fprintf(out, "  %s  %s, %s: %d of %d parts match%s\n", s.ID, textsafe.Clean(s.Name), textsafe.Clean(s.Account.Name), s.Shared, s.Of, note)
		}
	}
}

func adminVersion(d api.AdminDevice) string {
	if d.AgentVersion == nil {
		return "unknown"
	}
	return textsafe.Clean(*d.AgentVersion)
}

func adminDay(ms *int64) string {
	if ms == nil {
		return "never"
	}
	return time.UnixMilli(*ms).Format("2006-01-02")
}

func adminState(d api.AdminDevice) string {
	switch {
	case d.Blocked:
		return "blocked"
	case d.RevokedAt != nil:
		return "revoked"
	}
	return "connected"
}

var deviceErrs = map[string]string{
	"forbidden":            "only an administrator's computers can do this; use the website (Admin) or a computer of an administrator's account",
	"device_not_found":     "there is no computer with that id (see: foxsync admin devices)",
	"invalid_id":           "that is not a computer's id (see: foxsync admin devices)",
	"own_computer":         "that is the computer you are working on, or it has the same hardware: nothing was done",
	"no_hardware_id":       "this computer has sent no hardware id (foxsync before 0.13, or a virtual machine). It can be revoked, not blocked",
	"too_few_parts":        "this computer has too little to recognise it again (a block needs two parts, not only disks). It can be revoked",
	"already_blocked":      "this computer is already blocked",
	"not_same_hardware":    "a computer given with --also shares no hardware with this one (see: foxsync admin devices show)",
	"not_blocked":          "this computer is not blocked",
	"no_settings_key":      "this server has no SETTINGS_KEY yet, so it cannot block. Whoever runs it sets one: npx wrangler secret put SETTINGS_KEY (32 random bytes in base64)",
	"invalid_settings_key": "the server's SETTINGS_KEY is not 32 bytes in base64, so it cannot block",
}

func blockableErr(b string) error {
	if m, ok := deviceErrs[b]; ok {
		return errors.New(m)
	}
	return nil
}

func explainDeviceErr(err error) error {
	var ae *api.APIError
	if errors.As(err, &ae) {
		if m, ok := deviceErrs[ae.Code]; ok {
			return errors.New(m)
		}
	}
	return err
}
