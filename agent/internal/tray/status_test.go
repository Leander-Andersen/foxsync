package tray

import (
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"foxsync/internal/crypt"
	"foxsync/internal/paths"
	"foxsync/internal/state"
)

func TestField(t *testing.T) {
	l := `ts=2026-12-02T10:00:00Z level=warn msg="push failed" profile="01ABC" err="a \"quoted\" word"`
	for k, want := range map[string]string{"ts": "2026-12-02T10:00:00Z", "level": "warn", "msg": "push failed", "profile": "01ABC", "err": `a "quoted" word`, "nope": ""} {
		if got := field(l, k); got != want {
			t.Errorf("field(%q) = %q, want %q", k, got, want)
		}
	}
}

func TestRecentProblem(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	line := func(ago time.Duration, level, msg string) string {
		return `ts=` + now.Add(-ago).Format(time.RFC3339) + ` level=` + level + ` msg="` + msg + `"`
	}
	cases := []struct {
		name  string
		lines []string
		want  bool
	}{
		{"empty", nil, false},
		{"info only", []string{line(time.Minute, "info", "engine ready")}, false},
		{"fresh error", []string{line(2*time.Minute, "error", "account disabled")}, true},
		{"fresh failure warning", []string{line(time.Minute, "warn", "push failed")}, true},
		{"harmless warning", []string{line(time.Minute, "warn", "linked profile was last opened by the other browser")}, false},
		{"old error", []string{line(time.Hour, "error", "x"), line(time.Minute, "info", "ok")}, false},
	}
	for _, c := range cases {
		if got := recentProblem(c.lines, now); got != c.want {
			t.Errorf("%s: got %v want %v (%s)", c.name, got, c.want, strings.Join(c.lines, " | "))
		}
	}
}

func TestReport(t *testing.T) {
	now := time.Date(2026, 12, 3, 23, 41, 0, 0, time.UTC)
	ti, b := Report("== x\n  uploaded: nothing changed\nsummary: 1 profile(s) synced at 23:41:00: 0 uploaded, 0 downloaded, 1 unchanged, 0 with deferred files, 0 problem(s)\n", "", nil, now)
	if ti != "foxsync: synced 23:41" || !strings.Contains(b, "1 profile(s) synced") {
		t.Errorf("success: %q %q", ti, b)
	}
	ti, b = Report("", "error: layer common: boom\nfoxsync: \n", errors.New("exit status 1"), now)
	if ti != "foxsync: sync did not finish" || b != "foxsync:" {
		t.Errorf("failure: %q %q", ti, b)
	}
}

func TestUpdateOffer(t *testing.T) {
	d := t.TempDir()
	st := &state.State{Env: paths.Env{Home: d, ConfigDir: d + "/c", DataDir: d + "/d"}}
	off := false
	if UpdateOffer(st, "1.0.0") != "" {
		t.Fatal("nothing pending: no entry")
	}
	_ = st.SetPendingUpdate(&state.PendingUpdate{Version: "1.1.0"})
	if UpdateOffer(st, "1.0.0") != "" {
		t.Fatal("automatic installs are on: the daemon installs it, no entry")
	}
	_ = st.SaveSyncSettings(state.SyncSettingsCache{AutoUpdate: &off})
	if UpdateOffer(st, "1.0.0") != "1.1.0" {
		t.Fatal("account off + pending: entry")
	}
	if UpdateOffer(st, "1.1.0") != "" {
		t.Fatal("already installed: no entry")
	}
	_ = st.SetDeviceAutoUpdate(state.DeviceAlways)
	if UpdateOffer(st, "1.0.0") != "" {
		t.Fatal("device always: no entry")
	}
	_ = st.SetPendingUpdate(&state.PendingUpdate{Version: "1.1.0", PolicyOff: true})
	if UpdateOffer(st, "1.0.0") != "1.1.0" {
		t.Fatal("policy off beats device always: entry")
	}
}

func TestComputeDeletedNotice(t *testing.T) {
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
	if err := st.AddNotice(state.DeletedNotice{LogicalID: "01HZZZZZZZZZZZZZZZZZZZZZZZ", LogicalName: "x", Path: d + "/p", Family: "firefox", DetectedAt: 1}); err != nil {
		t.Fatal(err)
	}
	s := Compute(st, time.Now(), false, false)
	if s.Kind != KindAttention || !strings.Contains(s.Line, "deleted") {
		t.Fatalf("got %+v", s)
	}
}

func TestWaitingDevices(t *testing.T) {
	d := t.TempDir()
	st := &state.State{Env: paths.Env{Home: d, ConfigDir: d + "/c", DataDir: d + "/d"}}
	if err := st.MkdirData(st.Env.DataDir); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if len(Waiting(st, now)) != 0 {
		t.Fatal("nothing waits at the start")
	}
	if err := st.SaveWaitingDevices([]state.WaitingDevice{{ID: "A", Name: "new\nlaptop\x1b[0m"}}, now); err != nil {
		t.Fatal(err)
	}
	w := Waiting(st, now)
	if len(w) != 1 || w[0].ID != "A" || strings.ContainsAny(w[0].Name, "\n\x1b") {
		t.Fatalf("waiting: %+v", w)
	}
	if len(Waiting(st, now.Add(10*time.Minute))) != 0 {
		t.Fatal("a note older than the daemon's refresh window must not count")
	}
	if n := CleanName(strings.Repeat("x", 100)); len([]rune(n)) != 41 {
		t.Fatalf("long names are cut: %d", len([]rune(n)))
	}
	if CleanName("\n") != "another computer" {
		t.Fatal("empty name")
	}
	// notified ids are remembered and forgotten once the device stops waiting
	if got := st.NotifiedWaiting(); len(got) != 0 {
		t.Fatal(got)
	}
	_ = st.SetNotifiedWaiting([]string{"A"})
	if !st.NotifiedWaiting()["A"] {
		t.Fatal("not remembered")
	}
	_ = st.SetNotifiedWaiting(nil)
	if st.NotifiedWaiting()["A"] {
		t.Fatal("not forgotten")
	}
}

func TestComputeWaitingToJoin(t *testing.T) {
	d := t.TempDir()
	st := &state.State{Env: paths.Env{Home: d, ConfigDir: d + "/c", DataDir: d + "/d"}}
	cfg := &state.Config{Server: "http://127.0.0.1:1", DeviceID: "d", Mappings: []state.Mapping{{Path: d + "/p", Family: "waterfox", LogicalID: "01HZZZZZZZZZZZZZZZZZZZZZZZ", LogicalName: "x", FirstTransfer: state.TransferAdopt}}}
	if err := st.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	mk, _ := crypt.NewMasterKey()
	if _, err := st.AddKey("01HZZZZZZZZZZZZZZZZZZZZZZZ", mk); err != nil {
		t.Fatal(err)
	}
	_, _ = st.UpdateSetup(func(s *state.Setup) { s.Done = true })
	s := Compute(st, time.Now(), false, false)
	if s.Kind != KindAttention || !strings.Contains(s.Line, "Waterfox to close to join") {
		t.Fatalf("got %+v", s)
	}
}

// Text shortened for a notification must not end in half a character.
func TestShortenedTextKeepsWholeCharacters(t *testing.T) {
	long := strings.Repeat("a", 239) + strings.Repeat("é", 20)
	_, body := Report("", long, errors.New("exit status 1"), time.Now())
	for _, s := range []string{oneLine(long), body} {
		if !utf8.ValidString(s) || s != strings.Repeat("a", 239)+"…" {
			t.Errorf("cut badly: %q", s)
		}
	}
}

// Never "in sync" before anything was synced.
func TestComputeBeforeTheFirstSync(t *testing.T) {
	d := t.TempDir()
	st := &state.State{Env: paths.Env{Home: d, ConfigDir: d + "/c", DataDir: d + "/d"}}
	cfg := &state.Config{Server: "http://127.0.0.1:1", DeviceID: "d"}
	if err := st.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	mk, _ := crypt.NewMasterKey()
	if _, err := st.AddKey("01HZZZZZZZZZZZZZZZZZZZZZZZ", mk); err != nil {
		t.Fatal(err)
	}
	_, _ = st.UpdateSetup(func(s *state.Setup) { s.Done = true })
	unlock, err := st.TryLock("daemon.lock") // the background sync runs
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if s := Compute(st, time.Now(), false, false); s.Kind != KindOK || s.Line != "No profile on this computer is synced yet" {
		t.Fatalf("without a profile: %+v", s)
	}
	cfg.Mappings = []state.Mapping{{LogicalID: "01HZZZZZZZZZZZZZZZZZZZZZZZ", Family: "firefox", Path: d + "/p"}}
	if err := st.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if s := Compute(st, time.Now(), false, false); s.Kind != KindOK || s.Line != "Waiting for the first sync" {
		t.Fatalf("before the first sync: %+v", s)
	}
}
