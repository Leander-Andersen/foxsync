package uninstall

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"foxsync/internal/paths"
	"foxsync/internal/service"
	"foxsync/internal/state"
)

func setup(t *testing.T, server string) (*state.State, string, string) {
	t.Helper()
	h := t.TempDir()
	t.Setenv("FOXSYNC_HOME", h)
	env, err := paths.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	st := &state.State{Env: env}
	if err := st.SaveConfig(&state.Config{Server: server, DeviceID: "01HZZZZZZZZZZZZZZZZZZZZZZZ", DeviceName: "Work"}); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(h, "bin")
	put := func(p string) {
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []string{"foxsync", "foxsync.prev", "foxsync.old-1a", ".foxsync-update-9", "foxsync-notes.txt", "firefox"} {
		put(filepath.Join(bin, n))
	}
	profile := filepath.Join(h, ".mozilla", "firefox", "a.default", "prefs.js")
	put(profile)
	put(filepath.Join(env.DataDir, "backups", "b"))
	return st, bin, profile
}

func names(t *testing.T, dir string) string {
	t.Helper()
	var out []string
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return strings.Join(out, " ")
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

func TestUninstallKeepsSettings(t *testing.T) {
	st, bin, profile := setup(t, "http://127.0.0.1:1")
	o := Options{Exe: filepath.Join(bin, "foxsync"), DryRun: true}
	before := names(t, bin)
	if _, err := Run(context.Background(), st, o); err != nil || names(t, bin) != before || service.OptOut(st.Env, "service") {
		t.Fatalf("a dry run changed something: %v %s", err, names(t, bin))
	}
	o.DryRun = false
	r, err := Run(context.Background(), st, o)
	if err != nil || len(r.Notes) != 0 {
		t.Fatal(err, r.Notes)
	}
	if got := names(t, bin); got != "firefox foxsync-notes.txt" {
		t.Fatalf("program folder: %s", got)
	}
	if cfg, err := st.LoadConfig(); err != nil || cfg.DeviceID == "" || !exists(profile) || !exists(filepath.Join(st.Env.DataDir, "backups", "b")) {
		t.Fatal("the settings or the profile are gone", err)
	}
	if !service.OptOut(st.Env, "service") || !service.OptOut(st.Env, "desktop") {
		t.Fatal("nothing keeps foxsync from putting its entries back")
	}
}

// With Forget the folders go, a link in them is not followed, and an unreachable server is a note, not a failure.
func TestUninstallForget(t *testing.T) {
	st, bin, profile := setup(t, "http://127.0.0.1:1")
	if err := os.Symlink(filepath.Dir(profile), filepath.Join(st.Env.DataDir, "link")); err != nil {
		t.Skip(err)
	}
	r, err := Run(context.Background(), st, Options{Exe: filepath.Join(bin, "foxsync"), Forget: true})
	if err != nil || len(r.Notes) != 1 || !strings.Contains(r.Notes[0], "under Computers") {
		t.Fatal(err, r.Notes)
	}
	if exists(st.Env.DataDir) || exists(st.Env.ConfigDir) || !exists(profile) {
		t.Fatal("wrong things are left")
	}
}

// A computer that was already removed on the server is not something to report.
func TestUninstallForgetRevoked(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(401)
		_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
	}))
	defer srv.Close()
	st, bin, _ := setup(t, srv.URL)
	if err := st.RefreshStore().Save("fsr_" + strings.Repeat("a", 43)); err != nil {
		t.Fatal(err)
	}
	r, err := Run(context.Background(), st, Options{Exe: filepath.Join(bin, "foxsync"), Forget: true})
	if err != nil || len(r.Notes) != 0 {
		t.Fatal(err, r.Notes)
	}
}

func TestOnlyLeft(t *testing.T) {
	d := t.TempDir()
	if onlyLeft(d, "ui.log") {
		t.Fatal("empty folder")
	}
	_ = os.WriteFile(filepath.Join(d, "ui.log"), nil, 0o600)
	if !onlyLeft(d, "ui.log") || onlyLeft(d, "") {
		t.Fatal("only the log is left")
	}
	_ = os.WriteFile(filepath.Join(d, "keyring.json"), nil, 0o600)
	if onlyLeft(d, "ui.log") {
		t.Fatal("a key is left and nobody is told")
	}
}

func TestProgramFilesOnWindows(t *testing.T) {
	for n, want := range map[string]bool{"foxsync.exe": true, "FoxsyncW.exe": true, "foxsyncw.exe.prev": true, "foxsync.exe.old-7": true,
		"foxsync.pair": true, "foxsync.ico": true, "config.json": false, "daemon.log": false, "foxsync.exe.config": false} {
		if programFile(n, "foxsync.exe") != want {
			t.Errorf("%s: want %v", n, want)
		}
	}
}

func TestUninstallLeavesOtherPrograms(t *testing.T) {
	st, bin, _ := setup(t, "http://127.0.0.1:1")
	outside := filepath.Join(t.TempDir(), "foxsync")
	if err := os.WriteFile(outside, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, exe := range []string{outside, filepath.Join(bin, "firefox")} {
		if r, err := Run(context.Background(), st, Options{Exe: exe}); err != nil || len(r.Notes) != 1 || !exists(exe) {
			t.Fatalf("%s: %v %v", exe, err, r.Notes)
		}
	}
	d := filepath.Join(t.TempDir(), "Documents")
	_ = os.Mkdir(d, 0o755)
	if RemoveOwnDir(d) == nil || !exists(d) {
		t.Fatal("removed a folder that is not foxsync's")
	}
}

// The tray closes on request, and the background sync too.
func TestUninstallStopsTheTray(t *testing.T) {
	st, bin, _ := setup(t, "http://127.0.0.1:1")
	unlock, err := st.TryLock("tray.lock")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for !exists(filepath.Join(st.Env.DataDir, "tray.stop")) {
			time.Sleep(10 * time.Millisecond)
		}
		unlock()
	}()
	r, err := Run(context.Background(), st, Options{Exe: filepath.Join(bin, "foxsync")})
	if err != nil || len(r.Notes) != 0 || r.Done[0] != "closed the tray icon" {
		t.Fatal(err, r)
	}
}
