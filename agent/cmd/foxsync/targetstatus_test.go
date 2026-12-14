package main

import (
	"strings"
	"testing"

	"foxsync/internal/release"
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
