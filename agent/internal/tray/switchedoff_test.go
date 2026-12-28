package tray

import (
	"strings"
	"testing"
	"time"

	"foxsync/internal/crypt"
	"foxsync/internal/health"
	"foxsync/internal/service"
	"foxsync/internal/state"
)

// Switched off by the person: the grey mark and words that say so, not the red one.
func TestSwitchedOffIsGreyAndSaid(t *testing.T) {
	t.Setenv("FOXSYNC_HOME", t.TempDir())
	st, err := state.Open()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateConfig(func(c *state.Config) error {
		c.Server, c.DeviceID = "https://example.invalid", "dev1"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := service.SetOptOut(st.Env, "service", true); err != nil {
		t.Fatal(err)
	}
	var mk crypt.MasterKey
	if _, err := st.AddKey("k1", mk); err != nil {
		t.Fatal(err)
	}
	_, _ = st.UpdateSetup(func(s *state.Setup) { s.Done = true })
	s := Compute(st, time.Now(), false, false)
	s = withHealth(s, health.Report{Level: health.Attention, Problems: []health.Problem{{Code: health.SyncStopped, Why: health.SwitchedOff, Level: health.Attention, Text: "off"}}})
	if s.Kind != KindPaused || !strings.Contains(s.Line, "does not sync") {
		t.Fatalf("%+v", s)
	}
}
