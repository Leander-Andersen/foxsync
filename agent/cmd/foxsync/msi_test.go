package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"foxsync/internal/state"
	"foxsync/internal/uninstall"
)

// The address comes from the administrator or from the downloaded file's name, only for a computer not yet connected.
func TestWelcomeServer(t *testing.T) {
	fresh := &state.Config{}
	for _, c := range []struct{ property, file, want string }{
		{"", `C:\Users\Alice\Downloads\foxsync-setup-sync.example.org.msi`, "sync.example.org"},
		{"", `D:\foxsync-setup-sync.example.org_8443 (1).msi`, "sync.example.org:8443"},
		{"https://work.example.org", `foxsync-setup-sync.example.org.msi`, "work.example.org"},
		{"", `foxsync-0.14.0-b.2.msi`, ""},
		{"", "", ""},
	} {
		if got := welcomeServer(fresh, c.property, c.file); got != c.want {
			t.Errorf("%q %q: %q, want %q", c.property, c.file, got, c.want)
		}
	}
	if got := welcomeServer(&state.Config{DeviceID: "d", Server: "https://example.org"}, "", "foxsync-setup-sync.example.org.msi"); got != "" {
		t.Errorf("a connected computer is not asked: %q", got)
	}
}

// The MSI's Uninstall leaves no program file of foxsync's own beside the MSI's, and keeps settings and keys.
func TestMSIRemoveTidiesUpAndKeepsSettings(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FOXSYNC_HOME", home)
	st, err := state.Open()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateConfig(func(c *state.Config) error { c.Server, c.DeviceID = "https://example.org", "d"; return nil }); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, "program")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	old := exePath
	t.Cleanup(func() { exePath = old })
	exePath = filepath.Join(dir, "foxsyncw.exe")
	keep := []string{"foxsync.exe", "foxsyncw.exe", "foxsync.installed", "notes.txt"}
	gone := []string{"foxsync.ico", "foxsync.exe.prev", "foxsyncw.exe.old-12", "foxsync.pair", ".foxsync-update-77"}
	for _, n := range append(append([]string{}, keep...), gone...) {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := cmdMSIRemove(st, io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, n := range keep {
		if _, err := os.Stat(filepath.Join(dir, n)); err != nil {
			t.Errorf("%s is gone", n)
		}
	}
	for _, n := range gone {
		if _, err := os.Stat(filepath.Join(dir, n)); err == nil {
			t.Errorf("%s is left", n)
		}
	}
	cfg, err := st.LoadConfig()
	if err != nil || cfg.DeviceID != "d" {
		t.Fatalf("settings are gone: %v", err)
	}
}

// foxsync's own uninstall page leaves the MSI's programs to Windows Installer and says where to remove them.
func TestOwnUninstallLeavesAnMSIInstallToWindows(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FOXSYNC_HOME", home)
	st, err := state.Open()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(st.Env.Home, "program")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "foxsync.exe")
	for _, n := range []string{"foxsync.exe", "foxsync.installed"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	r, err := uninstall.Run(context.Background(), st, uninstall.Options{Exe: exe})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(exe); err != nil || !strings.Contains(strings.Join(r.Notes, "\n"), "Settings, Apps") {
		t.Fatalf("%v %q", err, r.Notes)
	}
}

// "Open foxsync" at the end of an install first closes the one that ran before, which may be too old to have been asked
// by the installer.
func TestWelcomeClosesTheOldOneFirst(t *testing.T) {
	t.Setenv("FOXSYNC_HOME", t.TempDir())
	t.Setenv("FOXSYNC_NO_BROWSER", "1")
	st, err := state.Open()
	if err != nil {
		t.Fatal(err)
	}
	old := closeRunning
	t.Cleanup(func() { closeRunning = old })
	closed := false
	closeRunning = func(*state.State) error { closed = true; return nil }
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_ = cmdWelcome(ctx, st, nil, io.Discard, io.Discard)
	if !closed {
		t.Fatal("the old one was not closed")
	}
}

// After an install the background sync runs again when it ran before it, and only then.
func TestMSIResume(t *testing.T) {
	t.Setenv("FOXSYNC_HOME", t.TempDir())
	st, err := state.Open()
	if err != nil {
		t.Fatal(err)
	}
	old := resumeSync
	t.Cleanup(func() { resumeSync = old })
	started := 0
	resumeSync = func(*state.State, io.Writer) { started++ }
	if err := cmdMSIResume(st, io.Discard); err != nil || started != 0 {
		t.Fatal("started although nothing ran before", err)
	}
	if err := os.MkdirAll(filepath.Dir(st.DataPath(resumeFile)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(st.DataPath(resumeFile), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := cmdMSIResume(st, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	if started != 1 {
		t.Fatalf("started %d times", started)
	}
}
