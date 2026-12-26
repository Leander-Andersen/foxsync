package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"sort"
	"strings"

	"foxsync/internal/api"
	"foxsync/internal/engine"
	"foxsync/internal/merge"
)

// foxsync conflicts [<profile>]
// foxsync conflicts resolve <profile> --keep current|other (--all | --all-auto | <conflict-id>...) [--yes]
// foxsync conflicts rules [<kind> auto|ask]
//
// The CLI side of the GUI's Conflicts page: list what needs the owner and what was resolved automatically (and by
// which rule), then keep the current value or use the other side. Either way the entry leaves the list (the replaced
// value stays in the history). "rules" shows and sets, per kind, whether a real conflict is decided by its rule or
// waits for the owner.
func cmdConflicts(ctx context.Context, e *engine.Engine, args []string, in io.Reader, out io.Writer) error {
	if len(args) > 0 && args[0] == "resolve" {
		return cmdConflictsResolve(ctx, e, args[1:], in, out)
	}
	if len(args) > 0 && args[0] == "rules" {
		return cmdConflictRules(e, args[1:], out)
	}
	fs := flag.NewFlagSet("conflicts", flag.ContinueOnError)
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 1 {
		return usageErr("usage: foxsync conflicts [<synced-profile>]")
	}
	ps, err := conflictProfiles(ctx, e, pos)
	if err != nil {
		return err
	}
	needs, autos := 0, 0
	for _, p := range ps {
		cs, err := e.Conflicts(ctx, p.ID)
		if err != nil {
			if len(pos) == 1 {
				return err
			}
			fmt.Fprintf(out, "%s: cannot read its conflicts here (%v)\n", p.Name, err)
			continue
		}
		if len(cs) == 0 {
			continue
		}
		var need, auto []engine.ConflictView
		for _, c := range cs {
			if c.Auto {
				auto = append(auto, c)
			} else {
				need = append(need, c)
			}
		}
		needs += len(need)
		autos += len(auto)
		fmt.Fprintf(out, "%s (%s): %d need you, %d resolved automatically\n", p.Name, p.ID, len(need), len(auto))
		show := func(title string, list []engine.ConflictView) {
			if len(list) == 0 {
				return
			}
			fmt.Fprintf(out, "%s:\n", title)
			for _, c := range list {
				fmt.Fprintf(out, "  %s  %-8s %-12s %s\n", c.ID, c.Layer, c.Kind, c.Key)
				kept := "current"
				if c.Auto {
					kept = "kept   "
				}
				fmt.Fprintf(out, "      %s: %s\n      other:   %s\n", kept, valueText(c.Kind, c.Current), valueText(c.Kind, c.Other))
				if c.Auto && c.Rule != "" {
					fmt.Fprintf(out, "      rule (%s): %s\n", c.RuleKind, c.Rule)
				}
				if !c.CanSwap && c.Kind == "extension-file" && c.Note != "" {
					fmt.Fprintf(out, "      (%s)\n", c.Note)
				} else if !c.CanSwap {
					fmt.Fprintf(out, "      (the other side cannot be put back from here; keep current to clear it)\n")
				}
			}
		}
		show("needs you", need)
		show("resolved automatically", auto)
	}
	if needs+autos == 0 {
		fmt.Fprintln(out, "no conflicts")
		return nil
	}
	fmt.Fprintln(out, "resolve: foxsync conflicts resolve <profile> --keep current|other (--all | --all-auto | <id>...)")
	fmt.Fprintln(out, "rules:   foxsync conflicts rules")
	return nil
}

// cmdConflictRules: list the rules, or set one kind to auto (the rule decides) or ask (the owner decides).
func cmdConflictRules(e *engine.Engine, args []string, out io.Writer) error {
	if len(args) == 2 {
		if err := e.SetConflictRule(args[0], args[1]); err != nil {
			return usageErr("%v (kinds: %s)", err, ruleKindNames())
		}
	} else if len(args) != 0 {
		return usageErr("usage: foxsync conflicts rules [<kind> auto|ask]")
	}
	for _, r := range e.ConflictRules() {
		mode := "auto: the rule decides"
		if r.Mode == "ask" {
			mode = "ask: waits for you"
		}
		fmt.Fprintf(out, "%-15s %-22s %s\n", r.Kind, mode, r.Title)
		fmt.Fprintf(out, "%-15s %s\n", "", r.Rule)
	}
	return nil
}

func ruleKindNames() string {
	var n []string
	for _, r := range merge.RuleKinds {
		n = append(n, r.Kind)
	}
	return strings.Join(n, ", ")
}

func cmdConflictsResolve(ctx context.Context, e *engine.Engine, args []string, in io.Reader, out io.Writer) error {
	fs := flag.NewFlagSet("conflicts resolve", flag.ContinueOnError)
	keep := fs.String("keep", "", "current (keep the value in use) or other (use the other side)")
	all := fs.Bool("all", false, "every conflict that needs you")
	allAuto := fs.Bool("all-auto", false, "every conflict that was resolved automatically")
	yes := fs.Bool("yes", false, "do it without asking")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	usage := "usage: foxsync conflicts resolve <synced-profile> --keep current|other (--all | --all-auto | <conflict-id>...) [--yes]"
	if len(pos) < 1 || (*keep != "current" && *keep != "other") || ((*all || *allAuto) == (len(pos) > 1)) {
		return usageErr("%s", usage)
	}
	ps, err := conflictProfiles(ctx, e, pos[:1])
	if err != nil {
		return err
	}
	p := ps[0]
	cs, err := e.Conflicts(ctx, p.ID)
	if err != nil {
		return err
	}
	want := map[string]bool{}
	for _, id := range pos[1:] {
		want[id] = true
	}
	action := "keep_current"
	if *keep == "other" {
		action = "keep_other"
	}
	picks := map[string]string{}
	for _, c := range cs {
		if !want[c.ID] && !(*all && !c.Auto) && !(*allAuto && c.Auto) {
			continue
		}
		delete(want, c.ID)
		a := action
		if a == "keep_other" && !c.CanSwap {
			if !*all && !*allAuto {
				return fmt.Errorf("conflict %s (%s %s) cannot use the other side from here; use --keep current", c.ID, c.Kind, c.Key)
			}
			continue // --all --keep other: leave these for the owner
		}
		picks[c.ID] = a
	}
	if len(want) > 0 {
		var ids []string
		for id := range want {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		return fmt.Errorf("no such conflict in %s: %s (run: foxsync conflicts %q)", p.Name, strings.Join(ids, ", "), p.Name)
	}
	n := len(picks)
	if n == 0 {
		fmt.Fprintln(out, "nothing to resolve")
		return nil
	}
	what := "keep the current value"
	if action == "keep_other" {
		what = "use the other side (it replaces the value in use on every computer)"
	}
	if err := confirmTyped(in, out, *yes, fmt.Sprintf("Resolve %d conflict(s) of %s: %s?", n, p.Name, what), "this changes the synced profile on every computer"); err != nil {
		return err
	}
	res, err := e.ResolveAll(ctx, p.ID, cs, picks)
	for _, r := range res.Layers {
		fmt.Fprintf(out, "%-8s %d resolved (new snapshot %s)\n", r.Layer, r.Resolved, r.Snapshot)
		if len(r.AppliedTo) > 0 {
			fmt.Fprintf(out, "         applied to %s\n", strings.Join(r.AppliedTo, ", "))
		}
		if len(r.Queued) > 0 {
			fmt.Fprintf(out, "         open now, applied when closed: %s\n", strings.Join(r.Queued, ", "))
		}
	}
	name := func(c engine.ConflictView) string { return fmt.Sprintf("%s %s %s (%s)", c.Layer, c.Kind, c.Key, c.ID) }
	for _, c := range res.Left {
		fmt.Fprintf(out, "not resolved: %s\n", name(c))
	}
	for _, c := range res.Changed {
		fmt.Fprintf(out, "changed meanwhile, look again: %s\n", name(c))
	}
	if res.Elsewhere > 0 {
		fmt.Fprintf(out, "%d already resolved elsewhere\n", res.Elsewhere)
	}
	for _, c := range res.New {
		fmt.Fprintf(out, "new since you asked, left for you: %s\n", name(c))
	}
	if err != nil {
		return err
	}
	if len(res.Left) > 0 {
		return fmt.Errorf("%d conflict(s) could not be resolved because the synced profile kept changing; run the command again", len(res.Left))
	}
	if len(res.Changed) > 0 {
		return fmt.Errorf("%d conflict(s) changed meanwhile and were not resolved; look again with: foxsync conflicts %q", len(res.Changed), p.Name)
	}
	return nil
}

// conflictProfiles: the synced profiles to look at (all with a head, or the one named by its id or name, or by a local
// profile linked to it).
func conflictProfiles(ctx context.Context, e *engine.Engine, sel []string) ([]api.Profile, error) {
	ps, err := e.API.ListProfiles(ctx)
	if err != nil {
		return nil, err
	}
	// a local profile (its name or folder) also names the synced profile it is linked to
	lids := map[string]bool{}
	if len(sel) == 1 {
		if ms, err := e.Mappings(sel[0]); err == nil {
			for _, m := range ms {
				lids[m.LogicalID] = true
			}
		}
	}
	var out []api.Profile
	for _, p := range ps {
		if p.Heads["common"] == nil && p.Heads["firefox"] == nil && p.Heads["waterfox"] == nil {
			continue
		}
		if len(sel) == 1 && p.ID != sel[0] && !strings.EqualFold(p.Name, sel[0]) && !lids[p.ID] {
			continue
		}
		out = append(out, p)
	}
	if len(sel) == 1 {
		switch {
		case len(out) == 0:
			return nil, fmt.Errorf("no synced profile named %q", sel[0])
		case len(out) > 1:
			var ids []string
			for _, p := range out {
				ids = append(ids, p.ID)
			}
			return nil, errors.New("several synced profiles are named " + sel[0] + "; use the id: " + strings.Join(ids, ", "))
		}
	}
	return out, nil
}

func valueText(kind string, v engine.ValueView) string {
	switch {
	case !v.Present:
		return "(not set / removed)"
	case kind == "bookmark":
		return strings.TrimSpace(v.Title + " " + v.URL)
	case kind == "look" && v.Look != nil:
		return fmt.Sprintf("icon %s, theme %s, from %s", orDash(v.Look.Avatar), v.Look.ThemeName, orDash(v.Look.From))
	case v.Text != "":
		return v.Text
	case v.Size > 0 || v.ContentID != "":
		return fmt.Sprintf("%d bytes, content %s", v.Size, orDash(v.ContentID))
	}
	return "present"
}
