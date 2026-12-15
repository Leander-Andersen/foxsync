package daemon

import (
	"testing"

	"foxsync/internal/api"
)

func TestTargetKeyNoticesALockAtTheSameVersion(t *testing.T) {
	plain := targetKeyOf(api.Target{Version: "0.11.0-b.2"})
	locked := targetKeyOf(api.Target{Version: "0.11.0-b.2", Locked: true})
	back := targetKeyOf(api.Target{Version: "0.11.0-b.2", Rollback: true, Locked: true})
	if plain == locked || locked == back || plain == back {
		t.Fatalf("keys must differ: %q %q %q", plain, locked, back)
	}
}
