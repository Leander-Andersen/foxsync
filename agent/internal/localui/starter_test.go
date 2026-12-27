package localui

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"foxsync/internal/platform"
	"foxsync/internal/state"
)

func starterPost(t *testing.T, srv *Server, path, body string) (int, string) {
	t.Helper()
	r, b := do(t, srv, "POST", path, map[string]string{"Authorization": "Bearer " + srv.Token, "Content-Type": "application/json",
		"Origin": "http://" + srv.ln.Addr().String()}, body)
	return r.StatusCode, b
}

func TestTheSameServerWrittenDifferentlyIsTheSame(t *testing.T) {
	srv, stop := start(t, time.Hour)
	defer stop()
	for _, p := range []string{"https://sync.example.org:443", "https://Sync.Example.org."} {
		srv.Opt.Policy = func() string { return p }
		if v := ask(t, srv, "?server=sync.example.org"); v.State != "ask" || !v.Admin {
			t.Errorf("policy %s: %+v", p, v)
		}
	}
	srv.Opt.Policy = func() string { return "" }
	srv.St.UpdateConfig(func(c *state.Config) error { c.Server, c.DeviceID = "https://Sync.example.org", "d"; return nil })
	if v := ask(t, srv, "?server=sync.example.org"); v.State != "same" {
		t.Errorf("%+v", v)
	}
}

// The computer-wide program's page installs; it changes nothing of the person's foxsync (a broken copy, say).
func TestAStartersPageOnlyInstalls(t *testing.T) {
	srv, stop := start(t, time.Hour)
	defer stop()
	srv.Opt.Policy = func() string { return "" }
	srv.Opt.InstallFor = func(context.Context, string, func(string)) error { return nil }
	srv.Opt.Repair = "It does not start."
	srv.St.UpdateConfig(func(c *state.Config) error { c.Server, c.DeviceID = "https://a.example.org", "d"; return nil })
	for _, path := range []string{"/local-api/sync", "/local-api/setup/start", "/local-api/setup/change-server", "/local-api/queue"} {
		if code, b := starterPost(t, srv, path, "{}"); code != http.StatusBadRequest || !strings.Contains(b, `"not_installed"`) {
			t.Error(path, code, b)
		}
	}
	if v := ask(t, srv, ""); v.State != "ask" || v.Host != "a.example.org" || v.Repair != "It does not start." {
		t.Fatalf("no way to repair: %+v", v)
	}
	if code, b := starterPost(t, srv, "/local-api/connect-to/install", `{"server":"a.example.org"}`); code != http.StatusAccepted {
		t.Fatal(code, b)
	}
}

// A page server of the computer-wide program is replaced by the person's own foxsync, not reused.
func TestEnsureServerDoesNotReuseAStartersServer(t *testing.T) {
	srv, stop := start(t, time.Hour)
	defer stop()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := srv.St.SaveUISession(state.UISession{URL: srv.URL(), PID: os.Getpid(), Starter: true}); err != nil {
		t.Fatal(err)
	}
	old := ExpectVersion
	ExpectVersion = "test"
	defer func() { ExpectVersion = old }()
	exe := filepath.Join(t.TempDir(), "foxsync") // does not exist: a new server is tried
	if url, err := EnsureServer(ctx, srv.St, exe); err == nil {
		t.Fatal("the starter's server was reused:", url)
	}
	// the other way round as well
	system := t.TempDir()
	os.WriteFile(filepath.Join(system, platform.SystemMarker), nil, 0o644)
	srv2, stop2 := start(t, time.Hour)
	defer stop2()
	srv2.St.SaveUISession(state.UISession{URL: srv2.URL(), PID: os.Getpid()})
	ExpectVersion = "test"
	if url, err := EnsureServer(ctx, srv2.St, filepath.Join(system, "foxsync")); err == nil {
		t.Fatal("a person's server served for the starter:", url)
	}
}

// Several links or clicks at once start one server.
func TestEnsureServerStartsOneAtATime(t *testing.T) {
	t.Setenv("FOXSYNC_HOME", t.TempDir())
	st, err := state.Open()
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := st.TryLock("ui-start.lock") // somebody else is starting it
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, err := EnsureServer(ctx, st, filepath.Join(t.TempDir(), "foxsync")); err == nil || !strings.Contains(err.Error(), "locked") && ctx.Err() == nil {
		t.Fatal("did not wait for the other start:", err)
	}
}
