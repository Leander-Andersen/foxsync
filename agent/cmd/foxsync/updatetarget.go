package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/engine"
	"foxsync/internal/release"
	"foxsync/internal/state"
	"foxsync/internal/textsafe"
)

// cmdUpdateTarget is the administrator's side of update control (DESIGN section 49): which version the computers run.
func cmdUpdateTarget(ctx context.Context, e *engine.Engine, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("update-target", flag.ContinueOnError)
	set := fs.String("set", "", "lock every computer to this version (a published release or test build), whatever channel it follows")
	rollback := fs.Bool("rollback", false, "with --set: mark it as an explicit roll back (computers install it although it is older, never below the signed floor)")
	clear := fs.Bool("clear", false, "remove the lock: every computer follows its update channel again")
	channel := fs.String("channel", "", "main or beta: the update channel every computer follows (the server's channel; computers never choose their own)")
	asJSON := fs.Bool("json", false, "print the state as JSON")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	if *rollback && *set == "" {
		return usageErr("--rollback goes with --set <version>")
	}
	if *set != "" && *clear {
		return usageErr("--set and --clear exclude each other")
	}
	if *channel != "" {
		if *channel != state.ChannelMain && *channel != state.ChannelBeta {
			return usageErr("--channel needs main or beta")
		}
		if err := e.API.SetServerChannel(ctx, *channel); err != nil {
			return explainAdminErr(err)
		}
		fmt.Fprintf(out, "server channel: every computer follows %s (unless an administrator set another for its account)\n", *channel)
	}
	switch {
	case *set != "":
		if err := e.API.SetUpdateTarget(ctx, *set, *rollback); err != nil {
			return explainAdminErr(err)
		}
		if *rollback {
			fmt.Fprintf(out, "locked with roll back: every computer installs %s (only when it is not below the signed floor)\n", *set)
		} else {
			fmt.Fprintf(out, "locked: every computer follows %s, whatever its channel\n", *set)
		}
	case *clear:
		if err := e.API.ClearUpdateTarget(ctx); err != nil {
			return explainAdminErr(err)
		}
		fmt.Fprintln(out, "lock removed: every computer follows its update channel again")
	}
	o, err := e.API.UpdateTarget(ctx)
	if err != nil {
		return explainAdminErr(err)
	}
	if *asJSON {
		b, _ := json.MarshalIndent(o, "", "  ")
		fmt.Fprintln(out, string(b))
		return nil
	}
	src := map[string]string{"set": "locked by an administrator", "default": "no lock: computers follow their channel"}[o.Target.Source]
	rb := ""
	if o.Target.Rollback {
		rb = ", roll back"
	}
	fmt.Fprintf(out, "server channel: %s (every computer follows it, unless an administrator set another for its account)\n", o.ServerChannel)
	fmt.Fprintf(out, "main:     %s (the newest plain release)\n", o.Channels.Main)
	fmt.Fprintf(out, "beta:     %s (the newest release or test build)\n", o.Channels.Beta)
	lock := "none"
	if o.Stored != nil {
		lock = o.Stored.Version
		if o.Stored.Rollback {
			lock += " (roll back)"
		}
	}
	fmt.Fprintf(out, "lock:     %s\n", lock)
	fmt.Fprintf(out, "target:   %s (%s%s)\n", o.Target.Version, src, rb)
	if o.Target.Stale {
		fmt.Fprintln(out, "          the version that was locked is no longer on the server, so the channels apply")
	}
	fmt.Fprintln(out, "published versions (newest first):")
	for _, a := range o.Available {
		kind := "release"
		if !a.Plain {
			kind = "test build"
		}
		extra := ""
		if a.MinVersion != "" {
			extra = ", floor " + a.MinVersion
		}
		fmt.Fprintf(out, "  %-18s %s%s\n", a.Version, kind, extra)
	}
	fmt.Fprintln(out, "computers by version:")
	for _, d := range o.DevicesByVer {
		v := "unknown (older than 0.11)"
		if d.Version != nil {
			v = *d.Version
		}
		fmt.Fprintf(out, "  %-26s %d\n", v, d.Count)
	}
	return nil
}

func explainAdminErr(err error) error {
	var ae *api.APIError
	if errors.As(err, &ae) {
		switch ae.Code {
		case "forbidden":
			return errors.New("only an administrator's computers can change the update target; use the website (Admin) or a computer of an administrator's account")
		case "version_not_published":
			return errors.New("that version is not published on the server (see: foxsync update-target)")
		}
	}
	return err
}

// cmdDevices lists the account's computers with the version each runs and when it was last seen.
func cmdDevices(ctx context.Context, e *engine.Engine, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("devices", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print JSON")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 0 && (pos[0] != "rename" || len(pos) != 3) {
		return usageErr("usage: foxsync devices [--json] | foxsync devices rename <id or name> <new name>")
	}
	raw, err := e.API.Overview(ctx)
	if err != nil {
		return err
	}
	var ov struct {
		Devices []struct {
			ID             string `json:"id"`
			Name           string `json:"name"`
			LastSeenAt     *int64 `json:"last_seen_at"`
			AgentVersion   string `json:"agent_version"`
			AgentVersionAt *int64 `json:"agent_version_at"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(raw, &ov); err != nil {
		return err
	}
	if *asJSON {
		b, _ := json.MarshalIndent(ov.Devices, "", "  ")
		fmt.Fprintln(out, string(b))
		return nil
	}
	if len(pos) == 3 {
		var ids []string
		for _, d := range ov.Devices {
			if d.ID == pos[1] {
				ids = []string{d.ID}
				break
			}
			if d.Name == pos[1] {
				ids = append(ids, d.ID)
			}
		}
		switch {
		case len(ids) == 0:
			return fmt.Errorf("no computer called %q in this account", pos[1])
		case len(ids) > 1:
			return fmt.Errorf("%d computers are called %q; give the id instead: %s", len(ids), pos[1], strings.Join(ids, ", "))
		}
		if err := e.RenameComputer(ctx, ids[0], pos[2]); err != nil {
			return err
		}
		fmt.Fprintf(out, "renamed to %s\n", strings.TrimSpace(pos[2]))
		return nil
	}
	cfg, _ := e.St.LoadConfig()
	for _, d := range ov.Devices {
		v := d.AgentVersion
		if v == "" {
			v = "unknown"
		}
		seen := "never"
		if d.LastSeenAt != nil {
			seen = time.UnixMilli(*d.LastSeenAt).Format("2006-01-02 15:04")
		}
		me := ""
		if cfg != nil && d.ID == cfg.DeviceID {
			me = "  (this computer)"
		}
		fmt.Fprintf(out, "%s  %-24s version %-14s last seen %s%s\n", d.ID, textsafe.Clean(d.Name), v, seen, me)
	}
	return nil
}

// printUpdateState is the version block of `foxsync status`: this computer's version, the server's target, the state.
func printUpdateState(out io.Writer, st *state.State) {
	fmt.Fprintf(out, "version:                         %s\n", version)
	n := st.LoadTargetNote()
	if n == nil {
		fmt.Fprintln(out, "server target:                   not checked yet (foxsync update --check)")
		return
	}
	a := &release.Assessment{Current: version, Target: n.Target, Rollback: n.Rollback, Floor: n.Floor, Action: release.Action(n.Action)}
	// the note may be older than the last install: judge it against what runs now
	if act, err := release.Decide(version, n.Target, n.Rollback, n.Floor); err == nil {
		a.Action = act
	}
	rb := ""
	if n.Rollback {
		rb = " (roll back)"
	}
	_, text := targetStatus(a, autoInstallOn(st))
	fmt.Fprintf(out, "update channel:                  %s\n", channelLine(st))
	fmt.Fprintf(out, "server target:                   %s%s\n", n.Target, rb)
	fmt.Fprintf(out, "update state:                    %s\n", text)
}
