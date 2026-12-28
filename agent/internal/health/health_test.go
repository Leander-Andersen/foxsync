package health

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/crypt"
	"foxsync/internal/diag"
	"foxsync/internal/state"
)

// healthy is a computer on which all is well: set up, a key, background sync running, autostart in place, both programs.
func healthy(t *testing.T, server string) (Env, *state.State) {
	t.Helper()
	t.Setenv("FOXSYNC_HOME", t.TempDir())
	st, err := state.Open()
	if err != nil {
		t.Fatal(err)
	}
	if server == "" {
		server = "https://example.invalid"
	}
	if _, err := st.UpdateConfig(func(c *state.Config) error {
		c.Server, c.DeviceID = server, "dev1"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var mk crypt.MasterKey
	if _, err := st.AddKey("k1", mk); err != nil {
		t.Fatal(err)
	}
	unlock, err := st.TryLock("daemon.lock")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(unlock)
	dir := t.TempDir()
	for _, f := range []string{"foxsync.exe", "foxsyncw.exe"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(f), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return Env{St: st, Exe: filepath.Join(dir, "foxsync.exe"), Version: "1.2.3", GOOS: "windows",
		VersionOf: func(string) string { return "1.2.3" }, Autostart: func() (string, string) { return "task", "" }}, st
}

func codes(r Report) []string {
	out := []string{}
	for _, p := range r.Problems {
		out = append(out, p.Code)
	}
	return out
}

func want(t *testing.T, env Env, level Level, list ...string) Report {
	t.Helper()
	r := Check(env)
	if got := codes(r); r.Level != level || !slices.Equal(got, append([]string{}, list...)) {
		t.Fatalf("level %s codes %v, want %s %v", r.Level, got, level, list)
	}
	for _, p := range r.Problems {
		if p.Text == "" || p.Fix == "" {
			t.Fatalf("%s has no words: %+v", p.Code, p)
		}
	}
	return r
}

func TestAllWellAndNotSetUp(t *testing.T) {
	env, st := healthy(t, "")
	want(t, env, OK)
	if _, err := st.UpdateConfig(func(c *state.Config) error { c.DeviceID = ""; return nil }); err != nil {
		t.Fatal(err)
	}
	env.Autostart = func() (string, string) { return "", "" }
	want(t, env, OK)
}

func TestProgramFiles(t *testing.T) {
	env, _ := healthy(t, "")
	dir := filepath.Dir(env.Exe)
	env.VersionOf = func(p string) string {
		if filepath.Base(p) == "foxsyncw.exe" {
			return "1.0.0"
		}
		return "1.2.3"
	}
	want(t, env, Broken, ProgramMismatch)
	// what happened: the console program removed while the windowless one runs on
	if err := os.Remove(env.Exe); err != nil {
		t.Fatal(err)
	}
	env.Exe = filepath.Join(dir, "foxsyncw.exe")
	r := want(t, env, Broken, ProgramMissing)
	p := r.Problems[0]
	if p.Action != ActRepair || !strings.Contains(p.Text, "foxsync.exe") || !strings.Contains(p.Text, "antivirus") || !strings.Contains(p.Fix, "administrator") {
		t.Fatalf("%+v", p)
	}
	env.GOOS, env.Exe = "linux", filepath.Join(dir, "gone")
	want(t, env, Broken, ProgramMissing)
	// the update that failed for the missing file is not said a second time
	NoteUpdate(env.St, "1.2.3", os.ErrNotExist)
	if err := env.St.UpdateHealth(func(n *state.HealthNote) { n.Update.Why = word(diag.CodeProgramMissing) }); err != nil {
		t.Fatal(err)
	}
	want(t, env, Broken, ProgramMissing)
}

func TestStoppedSignedOutPausedAutostart(t *testing.T) {
	env, st := healthy(t, "")
	env.Autostart = func() (string, string) { return "", "" }
	if env.GOOS == "windows" { // nobody was asked, or said no: nothing has to start it, so nothing is wrong
		want(t, env, OK)
		if err := os.WriteFile(st.DataPath("signin"), []byte("on\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want(t, env, Attention, AutostartOff)
	env, st = healthy(t, "")
	if err := st.SetRejected(true); err != nil {
		t.Fatal(err)
	}
	want(t, env, Broken, SignedOut)
	env, st = healthy(t, "")
	if err := st.SetUserPaused(true); err != nil {
		t.Fatal(err)
	}
	want(t, env, Attention, Paused)
}

func TestStoppedBackgroundSync(t *testing.T) {
	env, st := healthy(t, "")
	other := t.TempDir() // a home of its own, so that nothing holds the lock
	t.Setenv("FOXSYNC_HOME", other)
	st2, err := state.Open()
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ := st.LoadConfig()
	if err := st2.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	var mk crypt.MasterKey
	if _, err := st2.AddKey("k1", mk); err != nil {
		t.Fatal(err)
	}
	env.St = st2
	r := want(t, env, Broken, SyncStopped)
	if r.Problems[0].Action != ActRepair {
		t.Fatalf("%+v", r.Problems[0])
	}
	env.IsDaemon = true
	want(t, env, OK)
}

func TestServerAndUpdate(t *testing.T) {
	env, st := healthy(t, "")
	now := time.Now()
	env.Now = func() time.Time { return now }
	note := func(fn func(n *state.HealthNote)) {
		t.Helper()
		if err := st.UpdateHealth(fn); err != nil {
			t.Fatal(err)
		}
	}
	note(func(n *state.HealthNote) { n.ServerFailSince = now.Add(-time.Minute).UnixMilli() })
	want(t, env, OK) // a short gap says nothing
	note(func(n *state.HealthNote) { n.ServerFailSince = now.Add(-time.Hour).UnixMilli() })
	want(t, env, Attention, ServerUnreachable)
	note(func(n *state.HealthNote) { n.ServerFailSince = 0 })

	NoteUpdate(st, "1.2.3", errors.New("open x: operation did not complete successfully because the file contains a virus"))
	r := want(t, env, Attention, UpdateFailed)
	if r.Problems[0].Action != ActRetryUpdate || strings.Contains(r.Problems[0].Text, "open x") {
		t.Fatalf("%+v", r.Problems[0])
	}
	NoteUpdate(st, "1.2.3", nil)
	want(t, env, OK)
	note(func(n *state.HealthNote) {
		n.Update = &state.UpdateFailure{Since: now.UnixMilli(), Why: word(diag.CodeOffline), Running: "1.2.3"}
	})
	want(t, env, OK) // offline for a moment is not a failed update
	note(func(n *state.HealthNote) { n.Update.Running = "1.0.0"; n.Update.Why = word(diag.CodeBlocked) })
	want(t, env, OK) // another version runs since

	NoteWaiting(st, "1.2.3", true)
	want(t, env, OK)
	now = now.Add(25 * time.Hour)
	want(t, env, Attention, UpdateWaiting)
	NoteWaiting(st, "1.2.3", false)
	want(t, env, OK)
}

func TestProfiles(t *testing.T) {
	env, st := healthy(t, "")
	m := state.Mapping{LogicalID: "p1", LogicalName: "Work", Family: "firefox", Path: filepath.Join(t.TempDir(), "w")}
	if _, err := st.UpdateConfig(func(c *state.Config) error { c.Mappings = []state.Mapping{m}; return nil }); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := st.UpdateCopyHealth(m.Key(), func(c *state.CopyHealth) {
		c.FailSince, c.Why, c.Conflicts, c.HeldSince = now.UnixMilli(), word(diag.CodeDiskFull), 2, now.Add(-25*time.Hour).UnixMilli()
	}); err != nil {
		t.Fatal(err)
	}
	r := want(t, env, Attention, SyncFailing, ProfileConflict, ProfileBrowserOpen)
	for _, p := range r.Problems {
		if !strings.Contains(p.Text, `"Work"`) {
			t.Fatalf("which profile: %+v", p)
		}
	}
}

func TestSendOnlyChangesAndOnlyListedValues(t *testing.T) {
	var mu sync.Mutex
	var got []string
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.URL.Path == "/api/token" {
			_, _ = w.Write([]byte(`{"access_token":"fsa_` + strings.Repeat("b", 43) + `","refresh_token":"fsr_` + strings.Repeat("c", 43) + `","expires_in":900}`))
			return
		}
		mu.Lock()
		got = append(got, r.Method+" "+r.URL.Path+" "+string(b))
		w.WriteHeader(status)
		mu.Unlock()
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	t.Setenv("FOXSYNC_TEST", "1")
	t.Setenv("FOXSYNC_TEST_HEALTH_MS", "1")
	_, st := healthy(t, srv.URL)
	if err := st.RefreshStore().Save("fsr_" + strings.Repeat("a", 43)); err != nil {
		t.Fatal(err)
	}
	base, err := api.ParseServer(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	c := api.New(base, st.RefreshStore())
	send := func(rep Report) {
		t.Helper()
		time.Sleep(3 * time.Millisecond)
		if err := Send(context.Background(), st, c, "1.2.3", rep); err != nil {
			t.Fatal(err)
		}
	}
	rep := Report{Problems: []Problem{
		{Code: SyncFailing, Since: 9, Why: "disk_full", Text: `"Work" did not sync`},
		{Code: SyncFailing, Since: 5, Text: `"Shop" did not sync`},
		{Code: AutostartOff, Text: "x"},
	}}
	send(rep)
	send(rep) // nothing changed: nothing is sent
	if len(got) != 1 {
		t.Fatalf("%v", got)
	}
	body := got[0][strings.Index(got[0], "{"):]
	var v struct{ Codes []map[string]any }
	if err := json.Unmarshal([]byte(body), &v); err != nil || len(v.Codes) != 2 || v.Codes[0]["since"].(float64) != 5 || strings.Contains(body, "Work") || strings.Contains(body, "Shop") {
		t.Fatalf("%s", body)
	}
	status = http.StatusNotFound // an older server: quiet
	send(Report{})
	if len(got) != 2 || !strings.HasSuffix(got[1], `{"codes":[]}`) {
		t.Fatalf("%v", got)
	}
}

func TestRepairNeedsASetUpComputerAndSaysWhatItCouldNotDo(t *testing.T) {
	env, st := healthy(t, "http://127.0.0.1:1")
	env.GOOS = "linux"
	if err := os.Remove(env.Exe); err != nil {
		t.Fatal(err)
	}
	rep, err := Repair(context.Background(), env, nil)
	if err == nil || !slices.Contains(codes(rep), ProgramMissing) {
		t.Fatalf("%v %v", codes(rep), err)
	}
	if _, err := st.UpdateConfig(func(c *state.Config) error { c.DeviceID = ""; return nil }); err != nil {
		t.Fatal(err)
	}
	if rep, err := Repair(context.Background(), env, nil); err == nil || rep.Level != "" {
		t.Fatalf("%+v %v", rep, err)
	}
}
