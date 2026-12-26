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
  add <group> [--account A]... [--profile P]... [--clear-own] [--yes]
  remove <group> [--account A]... [--profile P]... [--yes]
  changes                               changes that can still be taken back
  cancel <change id>                    take one back (within a day)

A group, account or profile is named by its id or its exact name, an account also by an address. --yes: go on although
old versions will be deleted. Every command has --json. Groups are made and changed on the website, under Admin.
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
	yes := fs.Bool("yes", false, "go on although old versions will be deleted")
	asJSON := fs.Bool("json", false, "print JSON")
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
		return changeMembersCLI(ctx, e, g, change, *yes, *asJSON, out)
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
			fmt.Fprintf(out, "%s  %s by %s: %s (%s), %d account(s); nothing is deleted before %s\n", c.ID, at(c.At), c.Actor, c.Name, c.Action, c.Accounts, at(c.Until))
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
		var r map[string]any
		if err := e.API.BackupPost(ctx, "changes/"+id+"/cancel", map[string]any{}, &r); err != nil {
			return explainBackupErr(err)
		}
		if *asJSON {
			return printJSON(r)
		}
		fmt.Fprintln(out, "taken back: what was there before applies again")
		return nil
	}
	return usageErr("there is no command %q (foxsync admin backup lists them)", verb)
}

func limitText(l *int64) string {
	if l == nil {
		return ""
	}
	return fmt.Sprintf(", storage limit %.1f GiB", float64(*l)/(1<<30))
}

// changeMembersCLI counts what the change would delete, and saves it when that is nothing or the person said --yes.
func changeMembersCLI(ctx context.Context, e *engine.Engine, g backupGroup, change map[string]any, yes, asJSON bool, out io.Writer) error {
	var first struct {
		Affected []string `json:"affected"`
		Tightens bool     `json:"tightens"`
	}
	if err := e.API.BackupPost(ctx, "preview", map[string]any{"change": change}, &first); err != nil {
		return explainBackupErr(err)
	}
	versions, bytes, hit := 0, int64(0), 0
	for i := 0; i < len(first.Affected); i += 5 {
		var p struct {
			Accounts []struct {
				New   int   `json:"new_versions"`
				Bytes int64 `json:"bytes"`
			} `json:"accounts"`
		}
		if err := e.API.BackupPost(ctx, "preview", map[string]any{"change": change, "accounts": first.Affected[i:min(i+5, len(first.Affected))]}, &p); err != nil {
			return explainBackupErr(err)
		}
		for _, a := range p.Accounts {
			versions += a.New
			if a.New > 0 {
				hit++
				bytes += a.Bytes
			}
		}
	}
	warning := fmt.Sprintf("this deletes %d old version(s) in %d of %d account(s) and frees up to %.1f MiB, from tomorrow", versions, hit, len(first.Affected), float64(bytes)/(1<<20))
	if versions == 0 {
		warning = "this keeps fewer versions: nothing stored now goes, later versions are deleted sooner"
	}
	if (first.Tightens || versions > 0) && !yes {
		return errors.New(warning + ". Nothing was changed; to go on, run it again with --yes")
	}
	body := map[string]any{"accept_deletions": yes}
	for k, v := range change {
		if k != "kind" && k != "id" {
			body[k] = v
		}
	}
	var saved struct {
		Affected int    `json:"affected"`
		Until    *int64 `json:"hold_until"`
		ChangeID string `json:"change_id"`
	}
	if err := e.API.BackupPost(ctx, "groups/"+g.ID+"/members", body, &saved); err != nil {
		return explainBackupErr(err)
	}
	if asJSON {
		b, _ := json.MarshalIndent(saved, "", "  ")
		fmt.Fprintln(out, string(b))
		return nil
	}
	fmt.Fprintf(out, "saved: group %s, %d account(s) affected\n", g.Name, saved.Affected)
	if saved.Until != nil {
		fmt.Fprintf(out, "%s.\nNothing is deleted before %s. To take it back until then: foxsync admin backup cancel %s\n", warning, time.UnixMilli(*saved.Until).Format("2006-01-02 15:04"), saved.ChangeID)
	}
	return nil
}

func explainBackupErr(err error) error {
	var ae *api.APIError
	if !errors.As(err, &ae) {
		return err
	}
	text, ok := map[string]string{
		"forbidden":         "only an administrator's computers can do this; use the website (Admin) or a computer of an administrator's account",
		"not_found":         "this server is older than backup groups: update it first",
		"would_delete":      "this would delete old versions. Nothing was changed; to go on, run it again with --yes",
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
