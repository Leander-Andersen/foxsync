package main

import (
	"context"
	"strings"
	"testing"

	"foxsync/internal/paths"
	"foxsync/internal/release"
	"foxsync/internal/state"
)

// A pair repair at the running version must not read like an update to a new version.
func TestTargetStatusOfAPairRepair(t *testing.T) {
	a := &release.Assessment{Current: "1.2.3", Target: "1.2.3", Action: release.ActUpdate, Repair: true}
	for _, auto := range []bool{true, false} {
		if _, text := targetStatus(a, auto); !strings.Contains(text, "repair") {
			t.Fatalf("auto=%v: %q", auto, text)
		}
	}
	a.Repair = false
	if _, text := targetStatus(a, true); text != "updating to 1.2.3" {
		t.Fatalf("plain update: %q", text)
	}
}

func TestChannelLineSaysWhichChannelAndWhy(t *testing.T) {
	d := t.TempDir()
	st := &state.State{Env: paths.Env{Home: d, ConfigDir: d + "/c", DataDir: d + "/d"}}
	if got := channelLine(st); got != "not known yet (this computer follows the server)" {
		t.Fatalf("%q", got)
	}
	save := func(n state.TargetNote) {
		t.Helper()
		n.Target, n.Action = "0.11.0-b.2", "update"
		if err := st.SaveTargetNote(n); err != nil {
			t.Fatal(err)
		}
	}
	save(state.TargetNote{Channel: "main", ChannelSource: "server"})
	if got := channelLine(st); got != "main (server)" {
		t.Fatalf("%q", got)
	}
	save(state.TargetNote{Channel: "beta", ChannelSource: "server"})
	if got := channelLine(st); got != "beta (server)" {
		t.Fatalf("%q", got)
	}
	save(state.TargetNote{Channel: "beta", ChannelSource: "account"})
	if got := channelLine(st); got != "beta (set for this account by the administrator)" {
		t.Fatalf("%q", got)
	}
	save(state.TargetNote{Channel: "beta", ChannelSource: "account", Locked: true})
	if got := channelLine(st); got != "locked by the administrator to 0.11.0-b.2" {
		t.Fatalf("%q", got)
	}
}

// A computer follows the server: the per-computer and per-account channel flags are gone.
func TestSettingsHasNoChannelFlags(t *testing.T) {
	for _, flagName := range []string{"--update-channel", "--device-update-channel"} {
		var out, errw strings.Builder
		if err := cmdSettings(context.Background(), nil, []string{flagName, "beta"}, &out, &errw); err == nil {
			t.Fatalf("%s was accepted", flagName)
		}
	}
}
