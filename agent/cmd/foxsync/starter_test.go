package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"foxsync/internal/platform"
	"foxsync/internal/state"
)

func openedPages(t *testing.T) *[]string {
	t.Helper()
	old, pause := openPage, linkPause
	linkPause = 0
	t.Cleanup(func() { openPage, linkPause = old, pause })
	var routes []string
	openPage = func(_ context.Context, _ *state.State, route string, _ io.Writer) error {
		routes = append(routes, route)
		return nil
	}
	return &routes
}

func runFoxsync(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := run(context.Background(), args, strings.NewReader(""), &out, &out)
	return out.String(), err
}

// A link only opens the question: nothing is saved, and a bad link is not repeated.
func TestLinkURLOpensTheQuestionAndSavesNothing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FOXSYNC_HOME", home)
	routes := openedPages(t)
	for _, args := range [][]string{
		{"link", "foxsync://connect/sync.example.org"},
		{"link", "foxsync://connect/sync.example.org:8443/"},
		{"link", "foxsync://connect/localhost"},
		{"link", "foxsync://connect/sync.example.org", "--unlink"},
		{"link", `foxsync://enroll/"evil"`},
	} {
		if out, err := runFoxsync(t, args...); err != nil || strings.Contains(out, "evil") {
			t.Fatal(args, err, out)
		}
	}
	want := []string{"/connect-to?server=sync.example.org", "/connect-to?server=sync.example.org:8443", "/connect-to?bad=1", "/connect-to?bad=1", "/connect-to?bad=1"}
	if strings.Join(*routes, " ") != strings.Join(want, " ") {
		t.Fatalf("%q", *routes)
	}
	st, err := state.Open()
	if err != nil {
		t.Fatal(err)
	}
	if cfg, err := st.LoadConfig(); err != nil || cfg.Server != "" {
		t.Fatal("saved", cfg.Server, err)
	}
	if _, err := st.UpdateConfig(func(c *state.Config) error { c.Server, c.DeviceID = "https://a.example.org", "d1"; return nil }); err != nil {
		t.Fatal(err)
	}
	*routes = nil
	runFoxsync(t, "link", "foxsync://connect/a.example.org")
	runFoxsync(t, "link", "foxsync://connect/b.example.org")
	if strings.Join(*routes, " ") != " /connect-to?server=b.example.org" {
		t.Fatalf("%q", *routes)
	}
}

// The computer-wide program without an own copy does nothing of a person's foxsync, and never removes or updates itself.
func TestStarterWithoutAnOwnCopy(t *testing.T) {
	if platform.Elevated() {
		t.Skip("root is left alone")
	}
	system := t.TempDir()
	exe := filepath.Join(system, "foxsync")
	os.WriteFile(exe, []byte("x"), 0o755)
	os.WriteFile(filepath.Join(system, platform.SystemMarker), nil, 0o644)
	old := exePath
	exePath = exe
	t.Cleanup(func() { exePath = old })
	t.Setenv("FOXSYNC_HOME", t.TempDir())
	for _, args := range [][]string{{"status"}, {"sync"}, {"daemon"}, {"tray"}, {"enroll", "--server", "https://a.example.org"}, {"uninstall", "--yes"}, {"install-service"}} {
		if _, err := runFoxsync(t, args...); err == nil || !strings.Contains(err.Error(), "not installed for your account") {
			t.Errorf("%q: %v", args, err)
		}
	}
	if !autoRepairOff() {
		t.Error("a starter sets up nothing by itself")
	}
	st, _ := state.Open()
	if !notInstalled(st) {
		t.Fatal("not installed")
	}
	if err := cmdUpdate(context.Background(), st, nil, io.Discard, io.Discard); !errors.Is(err, errStarter) {
		t.Error("update:", err)
	}
	if err := cmdUninstall(context.Background(), st, nil, strings.NewReader(""), io.Discard); !errors.Is(err, errStarter) {
		t.Error("uninstall:", err)
	}
}
