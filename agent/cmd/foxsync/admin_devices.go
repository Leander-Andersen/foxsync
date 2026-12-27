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
	{name: "devices", help: "every computer: list, show, revoke, block, unblock, refused, allow (foxsync admin devices -h)", run: cmdAdminDevices},
}

// adminAnswers is where typed confirmations are read from.
var adminAnswers io.Reader = os.Stdin

const adminDevicesUsage = `usage: foxsync admin devices [--search words] [--state connected|revoked|blocked|stale|matches_block] [--limit n] [--all] [--json]
       foxsync admin devices show <id> [--json]
       foxsync admin devices revoke <id> [--yes]
       foxsync admin devices block <id> [--also <id>]... [--reason text] [--yes]
       foxsync admin devices unblock <id> [--yes]
       foxsync admin devices refused [--search code, computer or address] [--limit n] [--json]
       foxsync admin devices allow <refusal id> [--yes]`

type idList []string

func (l *idList) String() string     { return strings.Join(*l, ",") }
func (l *idList) Set(v string) error { *l = append(*l, v); return nil }

func cmdAdminDevices(ctx context.Context, e *engine.Engine, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("admin devices", flag.ContinueOnError)
	search := fs.String("search", "", "words of a computer's name, a person's name or an address")
	state := fs.String("state", "", "connected, revoked, blocked, stale or matches_block (connected, with a blocked one's hardware)")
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
	if len(words) == 1 && words[0] == "refused" {
		if *limit < 1 || *limit > 200 {
			return usageErr("--limit needs a number from 1 to 200")
		}
		return listRefusals(ctx, e, *search, *limit, *asJSON, out)
	}
	if len(words) == 2 && words[0] == "allow" {
		return allowRefused(ctx, e, words[1], *yes, out)
	}
	if len(words) != 2 || !slices.Contains([]string{"show", "revoke", "block", "unblock"}, words[0]) {
		return usageErr("%s", adminDevicesUsage)
	}
	action, id := words[0], words[1]
	d, err := e.API.AdminDevice(ctx, id)
	var gone *api.APIError
	if action == "unblock" && errors.As(err, &gone) && gone.Code == "device_not_found" {
		d, err = &api.AdminDeviceDetail{AdminDevice: api.AdminDevice{ID: id, Name: id}}, nil
	}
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
		warnOnlyKey(out, d)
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
		warnOnlyKey(out, d)
		fmt.Fprintln(out, "\nA blocked computer is disconnected now and refused when it asks to connect again, to any account.")
		fmt.Fprintln(out, "Its browser profiles stay on it. Somebody with enough skill, or an older foxsync, gets around a block;")
		fmt.Fprintln(out, "the lock that counts is that every new computer needs approval.")
		if len(also) > 0 {
			fmt.Fprintf(out, "Blocked with it: %s\n", strings.Join(also, ", "))
		}
		for _, s := range d.Same {
			if s.Match && !s.Blocked && !slices.Contains(also, s.ID) {
				fmt.Fprintf(out, "%s (%s) stays connected now, but will be refused too at its next connection (--also %s blocks it now).\n",
					textsafe.Clean(s.Name), textsafe.Clean(s.Account.Name), s.ID)
			}
		}
		if err := confirmDevice(out, *yes, name, fmt.Sprintf("Block %s?", name)); err != nil {
			return err
		}
		only, err := e.API.AdminBlockDevice(ctx, id, *reason, also)
		if err != nil {
			return explainDeviceErr(err)
		}
		fmt.Fprintf(out, "%s is blocked.\n", name)
		if len(only) > 0 {
			fmt.Fprintf(out, "Only revoked, not blocked (too little to recognise again): %s\n", textsafe.Clean(strings.Join(only, ", ")))
		}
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
// warnOnlyKey says so, also with --yes, before the only computer with an account's key is disconnected.
func warnOnlyKey(out io.Writer, d *api.AdminDeviceDetail) {
	if d.OnlyKey {
		fmt.Fprintln(out, "Warning: this may be the only computer with the key of this account. Without the recovery key, nobody can\nopen the synced profiles after this. Ask the person to save it first (foxsync on that computer, Account).")
	}
}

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
		if q.Get("cursor") == "" && !asJSON {
			if page.StaleBlocks > 0 {
				fmt.Fprintf(out, "WARNING: %d block(s) refuse nobody now: the server has not the SETTINGS_KEY they were made with.\n\n", page.StaleBlocks)
			}
			for _, b := range page.OrphanBlocks {
				fmt.Fprintf(out, "Blocked, the account was deleted: %s (by %s on %s; foxsync admin devices unblock %s)\n", b.ID, textsafe.Clean(b.By), adminDay(&b.At), b.ID)
			}
		}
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
	if b := d.Block; b != nil {
		fmt.Fprintf(out, "  blocked:     by %s on %s\n", textsafe.Clean(b.By), adminDay(&b.At))
		if b.Reason != nil {
			fmt.Fprintf(out, "  reason:      %s\n", textsafe.Clean(*b.Reason))
		}
		if b.Stale {
			fmt.Fprintln(out, "  WARNING:     this block refuses nobody now: the server has not the SETTINGS_KEY it was made with.")
		}
		if b.LetIn > 0 {
			fmt.Fprintf(out, "  let in:      %d computer(s) although they match\n", b.LetIn)
		}
	}
	if d.MatchesBlock && !d.Blocked {
		fmt.Fprintln(out, "  Same hardware as a blocked computer.")
	}
	if len(d.Same) > 0 {
		fmt.Fprintln(out, "Same hardware:")
		for _, s := range d.Same {
			note := ""
			switch {
			case !s.Match:
				note = " (possibly the same; a block of the one does not refuse the other)"
			case s.BoardOnly:
				note = " (mainboard and one network card only: may be a second-hand mainboard)"
			}
			fmt.Fprintf(out, "  %s  %s, %s: %d of %d parts match%s\n", s.ID, textsafe.Clean(s.Name), textsafe.Clean(s.Account.Name), s.Shared, s.Of, note)
		}
	}
}

func listRefusals(ctx context.Context, e *engine.Engine, search string, limit int, asJSON bool, out io.Writer) error {
	q := url.Values{"limit": {strconv.Itoa(limit)}}
	if search != "" {
		q.Set("q", search)
	}
	rows, total, err := e.API.AdminRefusals(ctx, q)
	if err != nil {
		return explainDeviceErr(err)
	}
	if asJSON {
		return printJSON(out, map[string]any{"refusals": rows, "total": total})
	}
	for _, r := range rows {
		block := "a computer of a deleted account"
		if r.Block.Name != nil {
			block = textsafe.Clean(*r.Block.Name)
		}
		fmt.Fprintf(out, "%s  %s  code %s  %s (%s %s)\n    by the block of %s: %d of %d parts (%s)", r.ID, time.UnixMilli(r.At).Format("2006-01-02 15:04"),
			textsafe.Clean(r.Code), textsafe.Clean(r.Name), textsafe.Clean(r.Account.Name), textsafe.Clean(strings.Join(r.Account.Emails, ", ")),
			block, r.Shared, r.Of, textsafe.Clean(strings.Join(r.Matched, ", ")))
		if r.BoardOnly {
			fmt.Fprint(out, "; may be a second-hand mainboard")
		}
		if r.AllowedAt != nil {
			fmt.Fprint(out, "; let in since")
		}
		fmt.Fprintln(out)
	}
	fmt.Fprintf(out, "%d of %d refusals\n", len(rows), total)
	return nil
}

// allowRefused asks for the code of the refusal, which the refused person read out.
func allowRefused(ctx context.Context, e *engine.Engine, id string, yes bool, out io.Writer) error {
	if !yes {
		fmt.Fprintf(out, "That one computer can then be connected although a block matches it. The block stays for every other.\nType yes to confirm: ")
		line, _ := bufio.NewReader(adminAnswers).ReadString('\n')
		if strings.TrimSpace(line) != "yes" {
			return errors.New("not confirmed; nothing was done (--yes skips the question)")
		}
	}
	if err := e.API.AdminAllowRefused(ctx, id); err != nil {
		return explainDeviceErr(err)
	}
	fmt.Fprintln(out, "Let in. The person connects the computer again and it is approved as usual.")
	return nil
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
	"refusal_not_found":    "there is no refusal with that id (see: foxsync admin devices refused)",
	"refusal_stale":        "this refusal was recorded under another SETTINGS_KEY; let the person try to connect again",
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
