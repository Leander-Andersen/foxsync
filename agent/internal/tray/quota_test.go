package tray

import (
	"strings"
	"testing"
	"time"

	"foxsync/internal/crypt"
	"foxsync/internal/paths"
	"foxsync/internal/state"
)

func TestComputeQuotaAndWaiting(t *testing.T) {
	d := t.TempDir()
	st := &state.State{Env: paths.Env{Home: d, ConfigDir: d + "/c", DataDir: d + "/d"}}
	if err := st.SaveConfig(&state.Config{Server: "http://127.0.0.1:1", DeviceID: "d"}); err != nil {
		t.Fatal(err)
	}
	mk, _ := crypt.NewMasterKey()
	if _, err := st.AddKey("01HZZZZZZZZZZZZZZZZZZZZZZZ", mk); err != nil {
		t.Fatal(err)
	}
	_, _ = st.UpdateSetup(func(s *state.Setup) { s.Done = true })
	unlock, err := st.TryLock("daemon.lock") // "the daemon is running"
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	now := time.Now()
	if s := Compute(st, now, false, false); s.Kind != KindOK {
		t.Fatalf("quiet: %+v", s)
	}
	// a computer waiting for this device's key: attention icon
	if err := st.SaveWaitingDevices([]state.WaitingDevice{{ID: "A", Name: "new laptop"}}, now); err != nil {
		t.Fatal(err)
	}
	if s := Compute(st, now, false, false); s.Kind != KindAttention || !strings.Contains(s.Line, "waiting for your key") {
		t.Fatalf("waiting: %+v", s)
	}
	_ = st.SaveWaitingDevices(nil, now)
	// a quota refusal: attention icon with the plain message
	msg := "Storage quota reached: 19.9 GB of 20 GB. Delete old profiles or ask the administrator."
	if err := st.SaveQuotaNote(&state.QuotaNote{Quota: "storage_bytes", Message: msg + "\x1b[0m", At: now.UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	if s := Compute(st, now, false, false); s.Kind != KindAttention || !strings.Contains(s.Line, "Storage quota reached: 19.9 GB of 20 GB") || strings.Contains(s.Line, "\x1b") {
		t.Fatalf("quota: %+v", s)
	}
	if s := Compute(st, now.Add(30*time.Hour), false, false); s.Kind != KindOK {
		t.Fatalf("a stale quota note must not count: %+v", s)
	}
	_ = st.SaveQuotaNote(nil)
	if s := Compute(st, now, false, false); s.Kind != KindOK {
		t.Fatalf("cleared: %+v", s)
	}
}
