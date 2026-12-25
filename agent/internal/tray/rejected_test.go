package tray

import (
	"strings"
	"testing"
	"time"

	"foxsync/internal/crypt"
	"foxsync/internal/paths"
	"foxsync/internal/state"
)

// A revoked computer says so in the tray, with one notification, until it is connected again as a new device.
func TestComputeRejected(t *testing.T) {
	d := t.TempDir()
	st := &state.State{Env: paths.Env{Home: d, ConfigDir: d + "/c", DataDir: d + "/d"}}
	if err := st.SaveConfig(&state.Config{Server: "http://127.0.0.1:1", DeviceID: "old"}); err != nil {
		t.Fatal(err)
	}
	mk, _ := crypt.NewMasterKey()
	if _, err := st.AddKey("01HZZZZZZZZZZZZZZZZZZZZZZZ", mk); err != nil {
		t.Fatal(err)
	}
	_, _ = st.UpdateSetup(func(s *state.Setup) { s.Done = true })
	removed := func() bool {
		return strings.Contains(Compute(st, time.Now(), false, false).Line, "removed from the account")
	}
	if removed() || st.TakeRejectedNotice() {
		t.Fatal("removed before anything was refused")
	}
	for i := 0; i < 2; i++ { // the background sync notes it at every try
		if err := st.SetRejected(true); err != nil {
			t.Fatal(err)
		}
		if !removed() || st.TakeRejectedNotice() != (i == 0) {
			t.Fatalf("round %d: line %q", i, Compute(st, time.Now(), false, false).Line)
		}
	}
	if _, err := st.UpdateConfig(func(c *state.Config) error { c.DeviceID = "new"; return nil }); err != nil {
		t.Fatal(err)
	}
	if removed() {
		t.Fatal("still removed after it was connected again")
	}
}
