package main

import (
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
	if got := channelLine(st, false, "0.10.9"); got != "main (default)" {
		t.Fatalf("%q", got)
	}
	beta := "beta"
	if err := st.SaveSyncSettings(state.SyncSettingsCache{UpdateChannel: &beta}); err != nil {
		t.Fatal(err)
	}
	if got := channelLine(st, false, "0.11.0-b.2"); got != "beta (account default)" {
		t.Fatalf("%q", got)
	}
	if err := st.SetDeviceChannel("main"); err != nil {
		t.Fatal(err)
	}
	if got := channelLine(st, false, "0.10.9"); got != "main (this computer)" {
		t.Fatalf("%q", got)
	}
	if got := channelLine(st, true, "0.11.0-b.2"); got != "locked by the administrator to 0.11.0-b.2" {
		t.Fatalf("%q", got)
	}
}
