package main

// foxsync admin backup: backup groups (DESIGN section 97). Looking, moving accounts and profiles in and out, and taking
// a change back. Making and changing groups is on the website.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strings"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/engine"
)

var backupAdminCommands = []adminCommand{{name: "backup", help: "backup groups: which versions are kept (foxsync admin backup)", run: cmdAdminBackup}}

const backupUsage = `usage: foxsync admin backup <command>

  groups                                the groups, what each keeps and how many are in it
  show <group>                          one group and who is in it
  profiles [search]                     synced profiles and where their rules come from
  add <group> [--account A]... [--profile P]... [--clear-own] [--confirm CODE]
  remove <group> [--account A]... [--profile P]... [--confirm CODE]
  changes                               changes that still wait
  cancel <change id> [--confirm CODE]   take one back (within a day)
  storage <account>                     where the account's stored bytes are
  cleanup <account> [--profile P] --yes delete now what the settings no longer keep (without --yes: only say)

A group, account or profile is named by its id or its exact name, an account also by an address. A command that would
delete old versions changes nothing and says how many, with a code: run it again with --confirm CODE to go on. Every
command has --json. Groups are made and changed on the website, under Admin.
`

type ruleSet struct {
	Last    int `json:"keep_last"`
	Hourly  int `json:"keep_hourly"`
	Daily   int `json:"keep_daily"`
	Weekly  int `json:"keep_weekly"`
	Monthly int `json:"keep_monthly"`
	Yearly  int `json:"keep_yearly"`
}

func (r ruleSet) String() string {
	var p []string
	for _, x := range []struct {
		n    int
		what string
	}{{r.Last, "last"}, {r.Hourly, "hourly"}, {r.Daily, "daily"}, {r.Weekly, "weekly"}, {r.Monthly, "monthly"}, {r.Yearly, "yearly"}} {
		if x.n > 0 {
			p = append(p, fmt.Sprintf("%d %s", x.n, x.what))
		}
	}
	if len(p) == 0 {
		return "every version"
	}
	return strings.Join(p, ", ")
}

type backupGroup struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Rules    ruleSet `json:"rules"`
	Limit    *int64  `json:"limit_bytes"`
	Accounts int     `json:"accounts"`
	Profiles int     `json:"profiles"`
}

// named is an account or profile as the lists and member lists give it.
type named struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Emails  []string `json:"emails"`
	Source  string   `json:"source"`
	Count   int      `json:"versions"`
	Account *struct {
		Name string `json:"name"`
	} `json:"account"`
	Group *struct {
		Name string `json:"name"`
	} `json:"group"`
}

type backupList struct {
	Groups   []backupGroup `json:"groups"`
	Profiles []named       `json:"profiles"`
	Accounts []named       `json:"accounts"`
	Members  []named       `json:"members"`
	Next     string        `json:"next_cursor"`
	Total    int           `json:"total"`
}

var ulidRe = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)

// backupAll reads every page of a list.
func backupAll(ctx context.Context, e *engine.Engine, path string, q url.Values) (*backupList, error) {
	all := &backupList{}
	q.Set("limit", "200")
	for {
		var page backupList
		if err := e.API.BackupGet(ctx, path+"?"+q.Encode(), &page); err != nil {
			return nil, explainBackupErr(err)
		}
		all.Groups = append(all.Groups, page.Groups...)
		all.Profiles = append(all.Profiles, page.Profiles...)
		all.Accounts = append(all.Accounts, page.Accounts...)
		all.Members = append(all.Members, page.Members...)
		all.Total = page.Total
		if page.Next == "" {
			return all, nil
		}
		q.Set("cursor", page.Next)
	}
}

// onlyMatch turns what was typed into one id: the id itself, or the one entry with that name or address.
func onlyMatch(what, typed string, list []named) (string, error) {
	var found []string
	for _, n := range list {
		match := strings.EqualFold(n.Name, typed)
		for _, m := range n.Emails {
			match = match || strings.EqualFold(m, typed)
		}
		if match {
			found = append(found, n.ID)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return "", fmt.Errorf("there is no %s %q (foxsync admin backup %ss lists them)", what, typed, what)
	}
	return "", fmt.Errorf("%d %ss are called %q: use the id (%s)", len(found), what, typed, strings.Join(found, ", "))
}

func findGroup(ctx context.Context, e *engine.Engine, typed string) (backupGroup, error) {
	l, err := backupAll(ctx, e, "groups", url.Values{})
	if err != nil {
		return backupGroup{}, err
	}
	for _, g := range l.Groups {
		if g.ID == typed || strings.EqualFold(g.Name, typed) {
			return g, nil
		}
	}
	return backupGroup{}, fmt.Errorf("there is no group %q (foxsync admin backup groups lists them)", typed)
}

// findMember resolves an account or profile (path "accounts" or "profiles").
func findMember(ctx context.Context, e *engine.Engine, path, typed string) (string, error) {
	if ulidRe.MatchString(typed) {
		return typed, nil
	}
	q := url.Values{}
	if len(typed) <= 100 {
		q.Set("q", typed)
	}
	l, err := backupAll(ctx, e, path, q)
	if err != nil {
		return "", err
	}
	return onlyMatch(strings.TrimSuffix(path, "s"), typed, append(l.Accounts, l.Profiles...))
}

type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, ",") }
func (l *listFlag) Set(s string) error { *l = append(*l, s); return nil }

func cmdAdminBackup(ctx context.Context, e *engine.Engine, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("admin backup", flag.ContinueOnError)
	var accounts, profiles listFlag
	fs.Var(&accounts, "account", "an account (id, name or address)")
	fs.Var(&profiles, "profile", "a synced profile (id or name)")
	clearOwn := fs.Bool("clear-own", false, "add: remove the accounts' own rules, so that the group's apply")
	confirm := fs.String("confirm", "", "go on: the code of the refusal, which says how many versions go")
	asJSON := fs.Bool("json", false, "print JSON")
	yes := fs.Bool("yes", false, "cleanup: delete")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) == 0 {
		fmt.Fprint(out, backupUsage)
		return nil
	}
	verb, rest := pos[0], pos[1:]
	arg := func(what string) (string, error) {
		if len(rest) != 1 {
			return "", usageErr("foxsync admin backup %s needs %s", verb, what)
		}
		return rest[0], nil
	}
	printJSON := func(v any) error {
		b, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintln(out, string(b))
		return nil
	}
	switch verb {
	case "storage", "cleanup":
		typed, err := arg("an account")
		if err != nil {
			return err
		}
		if len(profiles) > 1 || (verb == "storage" && len(profiles) > 0) {
			return usageErr("cleanup takes at most one --profile")
		}
		id, err := findMember(ctx, e, "accounts", typed)
		if err != nil {
			return err
		}
		one := ""
		if len(profiles) == 1 {
			if one, err = findMember(ctx, e, "profiles", profiles[0]); err != nil {
				return err
			}
		}
		return accountStorageCLI(ctx, e, id, one, verb == "cleanup" && *yes, verb == "cleanup", *asJSON, out)
	case "groups":
		l, err := backupAll(ctx, e, "groups", url.Values{})
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(l.Groups)
		}
		if len(l.Groups) == 0 {
			fmt.Fprintln(out, "no groups yet: they are made on the website, under Admin")
		}
		for _, g := range l.Groups {
			fmt.Fprintf(out, "%s  %s: keeps %s%s; %d account(s), %d profile(s)\n", g.ID, g.Name, g.Rules, limitText(g.Limit), g.Accounts, g.Profiles)
		}
		return nil
	case "show":
		typed, err := arg("a group")
		if err != nil {
			return err
		}
		g, err := findGroup(ctx, e, typed)
		if err != nil {
			return err
		}
		a, err := backupAll(ctx, e, "groups/"+g.ID+"/members", url.Values{"kind": {"account"}})
		if err != nil {
			return err
		}
		p, err := backupAll(ctx, e, "groups/"+g.ID+"/members", url.Values{"kind": {"profile"}})
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(map[string]any{"group": g, "accounts": a.Members, "profiles": p.Members})
		}
		fmt.Fprintf(out, "%s  (%s)\nkeeps %s%s\n", g.Name, g.ID, g.Rules, limitText(g.Limit))
		for _, m := range a.Members {
			fmt.Fprintf(out, "account  %s  %s %s\n", m.ID, m.Name, strings.Join(m.Emails, ", "))
		}
		for _, m := range p.Members {
			owner := ""
			if m.Account != nil {
				owner = " of " + m.Account.Name
			}
			fmt.Fprintf(out, "profile  %s  %s%s\n", m.ID, m.Name, owner)
		}
		return nil
	case "profiles":
		q := url.Values{}
		if len(rest) > 0 {
			q.Set("q", strings.Join(rest, " "))
		}
		l, err := backupAll(ctx, e, "profiles", q)
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(l.Profiles)
		}
		for _, p := range l.Profiles {
			owner, from := "", map[string]string{"own": "the account's own values", "default": "default", "builtin": "default"}[p.Source]
			if p.Account != nil {
				owner = p.Account.Name
			}
			if p.Group != nil && from == "" {
				from = "group " + p.Group.Name
			}
			fmt.Fprintf(out, "%s  %-20s %-20s %5d versions  %s\n", p.ID, p.Name, owner, p.Count, from)
		}
		return nil
	case "add", "remove":
		typed, err := arg("a group")
		if err != nil {
			return err
		}
		if len(accounts)+len(profiles) == 0 {
			return usageErr("name at least one --account or --profile")
		}
		g, err := findGroup(ctx, e, typed)
		if err != nil {
			return err
		}
		ids := map[string][]string{}
		for path, list := range map[string]listFlag{"accounts": accounts, "profiles": profiles} {
			for _, x := range list {
				id, err := findMember(ctx, e, path, x)
				if err != nil {
					return err
				}
				ids[path] = append(ids[path], id)
			}
		}
		change := map[string]any{"kind": "members", "id": g.ID, verb + "_accounts": ids["accounts"], verb + "_profiles": ids["profiles"], "clear_own": *clearOwn && verb == "add"}
		return changeMembersCLI(ctx, e, g, change, *confirm, *asJSON, out)
	case "changes":
		var l struct {
			Changes []struct {
				ID       string `json:"id"`
				At       int64  `json:"at"`
				Until    int64  `json:"until"`
				Actor    string `json:"actor"`
				Action   string `json:"action"`
				Name     string `json:"name"`
				Accounts int    `json:"accounts"`
				Cancel   bool   `json:"can_cancel"`
				Undone   bool   `json:"cancellation"`
				Deletes  bool   `json:"deletes"`
			} `json:"changes"`
		}
		if err := e.API.BackupGet(ctx, "changes", &l); err != nil {
			return explainBackupErr(err)
		}
		if *asJSON {
			return printJSON(l.Changes)
		}
		if len(l.Changes) == 0 {
			fmt.Fprintln(out, "no change is waiting")
		}
		at := func(ms int64) string { return time.UnixMilli(ms).Format("2006-01-02 15:04") }
		for _, c := range l.Changes {
			if c.Undone {
				effect := "nothing is deleted because of it"
				if c.Deletes {
					effect = "going back deletes old versions from " + at(c.Until)
				}
				fmt.Fprintf(out, "%s  %s by %s: cancelled: the change to %s; %s\n", c.ID, at(c.At), c.Actor, c.Name, effect)
				continue
			}
			note := ""
			if !c.Cancel {
				note = " (cannot be taken back)"
			}
			fmt.Fprintf(out, "%s  %s by %s: %s (%s), %d account(s); the rules from before go on until %s%s\n", c.ID, at(c.At), c.Actor, c.Name, c.Action, c.Accounts, at(c.Until), note)
		}
		return nil
	case "cancel":
		id, err := arg("the id of a change (foxsync admin backup changes)")
		if err != nil {
			return err
		}
		if !ulidRe.MatchString(id) {
			return usageErr("%q is not the id of a change", id)
		}
		var saved savedChange
		if err := e.API.BackupPost(ctx, "changes/"+id+"/cancel", confirmBody(map[string]any{}, *confirm), &saved); err != nil {
			return explainBackupErr(err)
		}
		if *asJSON {
			return printJSON(saved)
		}
		fmt.Fprintln(out, "taken back: what was there before applies again")
		saved.printWait(out)
		return nil
	}
	return usageErr("there is no command %q (foxsync admin backup lists them)", verb)
}

func limitText(l *int64) string {
	if l == nil {
		return ""
	}
	return fmt.Sprintf(", storage limit %.1f GB", float64(*l)/(1<<30))
}

// confirmBody adds the yes to a request, when the person gave the code of a refusal.
func confirmBody(body map[string]any, confirm string) map[string]any {
	if confirm != "" {
		body["accept_deletions"], body["confirm"] = true, confirm
	}
	return body
}

type savedChange struct {
	Affected int    `json:"affected"`
	Until    *int64 `json:"hold_until"`
	ChangeID string `json:"change_id"`
}

func (s savedChange) printWait(out io.Writer) {
	if s.Until != nil {
		fmt.Fprintf(out, "Until %s the rules from before go on. To take it back until then: foxsync admin backup cancel %s\n", time.UnixMilli(*s.Until).Format("2006-01-02 15:04"), s.ChangeID)
	}
}

// changeMembersCLI saves the change. The server refuses one that deletes more until it gets the code of that refusal.
func changeMembersCLI(ctx context.Context, e *engine.Engine, g backupGroup, change map[string]any, confirm string, asJSON bool, out io.Writer) error {
	body := map[string]any{}
	for k, v := range change {
		if k != "kind" && k != "id" {
			body[k] = v
		}
	}
	var saved savedChange
	if err := e.API.BackupPost(ctx, "groups/"+g.ID+"/members", confirmBody(body, confirm), &saved); err != nil {
		return explainBackupErr(err)
	}
	if asJSON {
		b, _ := json.MarshalIndent(saved, "", "  ")
		fmt.Fprintln(out, string(b))
		return nil
	}
	fmt.Fprintf(out, "saved: group %s, %d account(s) affected\n", g.Name, saved.Affected)
	saved.printWait(out)
	return nil
}

// wouldDelete is the refusal in words: what goes, and how to say yes to that.
func wouldDelete(ae *api.APIError) error {
	what := "this would delete old versions (too many accounts to count how many)"
	switch {
	case ae.Versions != nil && *ae.Versions > 0:
		what = fmt.Sprintf("this deletes %d old version(s), from tomorrow", *ae.Versions)
	case ae.Versions != nil:
		what = "this keeps fewer versions: nothing stored now goes, later versions are deleted sooner"
	}
	return fmt.Errorf("%s. Nothing was changed; to go on, run it again with --confirm %s", what, ae.Confirm)
}

func explainBackupErr(err error) error {
	var ae *api.APIError
	if !errors.As(err, &ae) {
		return err
	}
	if ae.Code == "would_delete" && ae.Confirm != "" {
		return wouldDelete(ae)
	}
	text, ok := map[string]string{
		"forbidden":         "only an administrator's computers can do this; use the website (Admin) or a computer of an administrator's account",
		"not_found":         "this server is older than backup groups: update it first",
		"cannot_cancel":     "a merge of accounts cannot be taken back",
		"is_cancellation":   "a cancellation cannot be cancelled; make the change again if you want it",
		"newer_rules":       "a newer foxsync set the backup rules; nothing is cleaned up until this server is updated",
		"changed_meanwhile": "something was changed meanwhile, so nothing was done. Look again and retry",
		"too_late":          "the day in which this change could be taken back is over",
		"already_cancelled": "this change was taken back already",
		"change_not_found":  "there is no change with that id (foxsync admin backup changes)",
		"group_not_found":   "that group is gone (foxsync admin backup groups)",
		"account_not_found": "there is no account with that id",
		"profile_not_found": "there is no synced profile with that id",
		"not_a_member":      "that is not in the group",
	}[ae.Code]
	if !ok {
		return err
	}
	return errors.New(text)
}

type accountStorage struct {
	Account   named  `json:"account"`
	Used      int64  `json:"used_bytes"`
	Limit     *int64 `json:"limit_bytes"`
	Removable int    `json:"removable"`
	Waiting   *int64 `json:"waiting_until"`
	Parts     []struct {
		Profile string `json:"profile_id"`
		Now     int64  `json:"now"`
		Older   int64  `json:"older"`
		Free    int64  `json:"freeable"`
	} `json:"parts"`
	Profiles []struct {
		ID        string `json:"id"`
		Name      string `json:"name"`
		Versions  int    `json:"versions"`
		Removable int    `json:"removable"`
	} `json:"profiles"`
}

// sizes are the bytes of one profile, or of all with "".
func (s accountStorage) sizes(profile string) (now, older, free int64) {
	for _, p := range s.Parts {
		if profile == "" || p.Profile == profile {
			now, older, free = now+p.Now, older+p.Older, free+p.Free
		}
	}
	return
}

func accountStorageCLI(ctx context.Context, e *engine.Engine, id, profile string, delete, cleanup, asJSON bool, out io.Writer) error {
	var st accountStorage
	if err := e.API.AccountStorageGet(ctx, id, &st); err != nil {
		return explainBackupErr(err)
	}
	if delete {
		body := map[string]any{}
		if profile != "" {
			body["profile_id"] = profile
		}
		var done struct {
			Removed int   `json:"snapshots_removed"`
			Before  int64 `json:"bytes_before"`
			After   int64 `json:"bytes_after"`
		}
		if err := e.API.AccountCleanup(ctx, id, body, &done); err != nil {
			return explainBackupErr(err)
		}
		if asJSON {
			return json.NewEncoder(out).Encode(done)
		}
		_, _, free := st.sizes(profile)
		freed := done.Before - done.After
		fmt.Fprintf(out, "%d old version(s) deleted, %s freed now\n", done.Removed, bytesText(freed))
		if free > freed {
			fmt.Fprintf(out, "another %s goes within a day\n", bytesText(free-freed))
		}
		return nil
	}
	if asJSON {
		return json.NewEncoder(out).Encode(st)
	}
	if cleanup {
		_, _, free := st.sizes(profile)
		n := st.Removable
		if profile != "" {
			n = 0
			for _, p := range st.Profiles {
				if p.ID == profile {
					n = p.Removable
				}
			}
		}
		fmt.Fprintf(out, "%d old version(s) can go, which frees %s. Nothing was deleted: add --yes to delete them.\n", n, bytesText(free))
		return nil
	}
	now, older, free := st.sizes("")
	fmt.Fprintf(out, "%s uses %s", st.Account.Name, bytesText(st.Used))
	if st.Limit != nil {
		fmt.Fprintf(out, " of %s", bytesText(*st.Limit))
	}
	fmt.Fprintf(out, "\nin use now %s, older versions %s, clean-up would free %s\n", bytesText(now), bytesText(older), bytesText(free))
	for _, p := range st.Profiles {
		n, o, f := st.sizes(p.ID)
		fmt.Fprintf(out, "%s  %-24s %s (%d versions; clean-up frees %s)\n", p.ID, p.Name, bytesText(n+o+f), p.Versions, bytesText(f))
	}
	return nil
}

func bytesText(n int64) string {
	v, unit := float64(n), "bytes"
	for _, u := range []string{"KB", "MB", "GB", "TB"} {
		if v < 1024 {
			break
		}
		v, unit = v/1024, u
	}
	if unit == "bytes" {
		return fmt.Sprintf("%d bytes", n)
	}
	return fmt.Sprintf("%.1f %s", v, unit)
}
