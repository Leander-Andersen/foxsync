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
)

// foxsync conflicts [<profile>]
// foxsync conflicts resolve <profile> --keep current|other (--all | <conflict-id>...) [--yes]
//
// The CLI side of the GUI's Conflicts page: list what was kept and what the other side had, then keep the current value
// or use the other side. Either way the conflict leaves the list (the replaced value stays in the history).
func cmdConflicts(ctx context.Context, e *engine.Engine, args []string, in io.Reader, out io.Writer) error {
	if len(args) > 0 && args[0] == "resolve" {
		return cmdConflictsResolve(ctx, e, args[1:], in, out)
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
	total := 0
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
		total += len(cs)
		fmt.Fprintf(out, "%s (%s): %d conflict(s)\n", p.Name, p.ID, len(cs))
		for _, c := range cs {
			fmt.Fprintf(out, "  %s  %-8s %-12s %s\n", c.ID, c.Layer, c.Kind, c.Key)
			fmt.Fprintf(out, "      current: %s\n      other:   %s\n", valueText(c.Kind, c.Current), valueText(c.Kind, c.Other))
			if !c.CanSwap {
				fmt.Fprintf(out, "      (the other side cannot be put back from here; keep current to clear it)\n")
			}
		}
	}
	if total == 0 {
		fmt.Fprintln(out, "no conflicts")
		return nil
	}
	fmt.Fprintln(out, "resolve: foxsync conflicts resolve <profile> --keep current|other (--all | <id>...)")
	return nil
}

func cmdConflictsResolve(ctx context.Context, e *engine.Engine, args []string, in io.Reader, out io.Writer) error {
	fs := flag.NewFlagSet("conflicts resolve", flag.ContinueOnError)
	keep := fs.String("keep", "", "current (keep the value in use) or other (use the other side)")
	all := fs.Bool("all", false, "every conflict of the profile")
	yes := fs.Bool("yes", false, "do it without asking")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	usage := "usage: foxsync conflicts resolve <synced-profile> --keep current|other (--all | <conflict-id>...) [--yes]"
	if len(pos) < 1 || (*keep != "current" && *keep != "other") || (*all == (len(pos) > 1)) {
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
	// one commit per layer: each layer has its own history
	byLayer := map[string]map[string]string{}
	snap := map[string]string{}
	n := 0
	for _, c := range cs {
		if !*all && !want[c.ID] {
			continue
		}
		delete(want, c.ID)
		a := action
		if a == "keep_other" && !c.CanSwap {
			if !*all {
				return fmt.Errorf("conflict %s (%s %s) cannot use the other side from here; use --keep current", c.ID, c.Kind, c.Key)
			}
			continue // --all --keep other: leave these for the owner
		}
		if byLayer[c.Layer] == nil {
			byLayer[c.Layer] = map[string]string{}
		}
		byLayer[c.Layer][c.ID] = a
		snap[c.Layer] = c.Snapshot
		n++
	}
	if len(want) > 0 {
		var ids []string
		for id := range want {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		return fmt.Errorf("no such conflict in %s: %s (run: foxsync conflicts %q)", p.Name, strings.Join(ids, ", "), p.Name)
	}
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
	layers := make([]string, 0, len(byLayer))
	for l := range byLayer {
		layers = append(layers, l)
	}
	sort.Strings(layers)
	for _, l := range layers {
		r, err := e.ResolveConflicts(ctx, p.ID, l, snap[l], byLayer[l])
		if err != nil {
			return fmt.Errorf("layer %s: %w", l, err)
		}
		fmt.Fprintf(out, "%-8s %d resolved (new snapshot %s)\n", l, r.Resolved, r.Snapshot)
		if len(r.AppliedTo) > 0 {
			fmt.Fprintf(out, "         applied to %s\n", strings.Join(r.AppliedTo, ", "))
		}
		if len(r.Queued) > 0 {
			fmt.Fprintf(out, "         open now, applied when closed: %s\n", strings.Join(r.Queued, ", "))
		}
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
