package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"

	"foxsync/internal/engine"
	"foxsync/internal/settingscopy"
)

// cmdSettingsCopy: foxsync settings-copy --from <profile> (--to a,b | --new <name>) [--only ...] [--dry-run] [--yes]
// (the same engine call as the GUI's "Copy settings from a profile"; DESIGN section 39).
func cmdSettingsCopy(ctx context.Context, e *engine.Engine, args []string, out io.Writer) error {
	const use = "usage: foxsync settings-copy --from <profile> --to <profile>[,<profile>...] [--only layout,theme,prefs,search,containers,extensions] [--dry-run] [--yes]\n       foxsync settings-copy --from <profile> --new <name> [--browser firefox|waterfox] [--only ...] [--dry-run]"
	fs := flag.NewFlagSet("settings-copy", flag.ContinueOnError)
	from := fs.String("from", "", "the profile to copy settings from")
	to := fs.String("to", "", "comma separated profiles to copy into")
	newName := fs.String("new", "", "create a new profile with this name and copy into it")
	browser := fs.String("browser", "", "browser of the new profile (default: the source's)")
	only := fs.String("only", "", "categories: layout,theme,prefs,search,containers,extensions (default: all but extensions)")
	dry := fs.Bool("dry-run", false, "list what would change, change nothing")
	yes := fs.Bool("yes", false, "really change the target profiles")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 0 || *from == "" || (*to == "") == (*newName == "") {
		return usageErr("%s", use)
	}
	cats, err := settingscopy.ParseCategories(*only)
	if err != nil {
		return usageErr("%v", err)
	}
	rq := engine.SettingsCopyReq{From: *from, New: *newName, Family: *browser, Categories: cats, DryRun: *dry}
	if *to != "" {
		for _, t := range strings.Split(*to, ",") {
			if t = strings.TrimSpace(t); t != "" {
				rq.To = append(rq.To, t)
			}
		}
		if !*dry && !*yes {
			return usageErr("this changes the target profiles' settings (the replaced files are saved first); look at it with --dry-run, then add --yes to do it")
		}
	}
	res, err := e.CopySettings(ctx, rq)
	if err != nil {
		return err
	}
	if res.NewProfile != nil {
		fmt.Fprintf(out, "created empty %s profile %q at %s\n", res.NewProfile.Family, res.NewProfile.Name, res.NewProfile.Path)
	}
	verb := "copied"
	if *dry {
		verb = "would copy"
		fmt.Fprintln(out, "dry run: nothing is changed")
	}
	for _, t := range res.Targets {
		name := t.Path
		if name == "" {
			name = "the new profile"
		}
		fmt.Fprintf(out, "%s into %s: %d change(s)\n", verb, name, len(t.Changes))
		for _, c := range t.Changes {
			fmt.Fprintf(out, "  %-10s %-7s %s %s\n", c.Category, c.Action, c.Kind, c.Name)
		}
		for _, n := range t.Notes {
			fmt.Fprintf(out, "  note: %s\n", n)
		}
		if t.Backup != "" {
			fmt.Fprintf(out, "  previous files saved in %s\n", t.Backup)
		}
	}
	if len(res.Extensions) > 0 {
		fmt.Fprintln(out, "extensions installed in the source profile:")
		for _, x := range res.Extensions {
			fmt.Fprintf(out, "  %s  %s\n", x.ID, x.Name)
		}
	}
	return nil
}
