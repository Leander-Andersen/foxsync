package main

import (
	"strings"
	"testing"

	"foxsync/internal/engine"
	"foxsync/internal/state"
)

func TestExtensionsHead(t *testing.T) {
	m := state.Mapping{LogicalName: "Work", Path: "p"}
	for want, st := range map[string]*engine.StoreStatus{
		"listed only":               {ListOnly: true},
		"installing by itself: on":  {Auto: true},
		"installing by itself: off": {},
	} {
		if got := extensionsHead(m, st); !strings.Contains(got, want) || !strings.HasPrefix(got, "Work (p), ") {
			t.Errorf("%q: %s", want, got)
		}
	}
}
