package health

import (
	"testing"

	"foxsync/internal/service"
	"foxsync/internal/state"
)

// What the person switched off is said, and is no fault; a background sync that stopped by itself is one.
func TestSwitchedOffIsNoFault(t *testing.T) {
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
	find := func() (Level, Problem) {
		for _, p := range Check(Env{St: st, Version: "1.2.3", Autostart: func() (string, string) { return "systemd", "" }}).Problems {
			if p.Code == SyncStopped {
				return p.Level, p
			}
		}
		t.Fatal("a stopped background sync is not said")
		return "", Problem{}
	}
	if level, p := find(); level != Broken || p.Why != "" {
		t.Fatalf("stopped by itself: %s %+v", level, p)
	}
	if err := service.SetOptOut(st.Env, "service", true); err != nil {
		t.Fatal(err)
	}
	if level, p := find(); level != Attention || p.Why != SwitchedOff {
		t.Fatalf("switched off: %s %+v", level, p)
	}
}
