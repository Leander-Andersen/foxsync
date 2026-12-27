package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"foxsync/internal/platform"
	"foxsync/internal/setup"
	"foxsync/internal/state"
)

func fakeStarter(t *testing.T) {
	t.Helper()
	system := t.TempDir()
	exe := filepath.Join(system, "foxsync")
	os.WriteFile(exe, []byte("x"), 0o755)
	os.WriteFile(filepath.Join(system, platform.SystemMarker), nil, 0o644)
	old, herr, tooOld := exePath, handOverErr, ownTooOld
	exePath = exe
	t.Cleanup(func() { exePath, handOverErr, ownTooOld = old, herr, tooOld })
}

func ownCopy(t *testing.T, home, content string) {
	t.Helper()
	dir := filepath.Join(home, ".local", "bin")
	os.MkdirAll(dir, 0o755)
	if err := os.WriteFile(filepath.Join(dir, "foxsync"), []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

// Many links at once open one page.
func TestManyLinksOpenOnePage(t *testing.T) {
	t.Setenv("FOXSYNC_HOME", t.TempDir())
	routes := openedPages(t)
	linkPause = 5e9
	for range 10 {
		if _, err := runFoxsync(t, "link", "foxsync://connect/sync.example.org"); err != nil {
			t.Fatal(err)
		}
	}
	if len(*routes) != 1 {
		t.Fatalf("%d pages: %q", len(*routes), *routes)
	}
}

// With an own copy that cannot be used, the starter does not work as the person's foxsync; it offers to repair it.
func TestStarterWithABrokenOwnCopyOnlyRepairs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the file names of this test")
	}
	fakeStarter(t)
	home := t.TempDir()
	t.Setenv("FOXSYNC_HOME", home)
	ownCopy(t, home, "garbage")
	for _, args := range [][]string{{"status"}, {"sync"}, {"daemon"}, {"tray"}, {"enroll", "--server", "https://a.example.org"}} {
		_, err := runFoxsync(t, args...)
		if err == nil || !strings.Contains(err.Error(), "Repair it with: foxsync setup") {
			t.Errorf("%q: %v", args, err)
		}
	}
	st, _ := state.Open()
	if !notInstalled(st) {
		t.Fatal("the starter's page would not install")
	}
}

// The variable that keeps a starter from going round in circles is not inherited by anything.
func TestHandoverVariableIsTakenOut(t *testing.T) {
	t.Setenv("FOXSYNC_HOME", t.TempDir())
	t.Setenv(platform.HandedOverEnv, "1")
	handOver(nil)
	if v, ok := os.LookupEnv(platform.HandedOverEnv); ok {
		t.Fatal("still there:", v)
	}
}

// An own foxsync from before 0.13 cannot answer a link: the starter does.
func TestStarterAnswersTheLinkForAnOldOwnCopy(t *testing.T) {
	if runtime.GOOS == "windows" || platform.Elevated() {
		t.Skip("a shell script as the own copy; root is never handed over")
	}
	fakeStarter(t)
	home := t.TempDir()
	t.Setenv("FOXSYNC_HOME", home)
	ran := filepath.Join(t.TempDir(), "ran")
	ownCopy(t, home, "#!/bin/sh\n[ \"$1\" = version ] && { echo 'foxsync 0.12.0 (x)'; exit 0; }\necho \"$@\" > "+ran+"\n")
	if _, handed := handOver([]string{"link", "foxsync://connect/sync.example.org"}); handed {
		t.Fatal("handed to a program that cannot read a link")
	}
	if _, err := os.Stat(ran); err == nil {
		t.Fatal("the old program ran")
	}
	st, _ := state.Open()
	if brokenOwn(st.Env) != "" {
		t.Fatal("an old copy is not a broken one")
	}
}

// After the window's or the page's install the address is shown once more: the installed foxsync is not given it as its
// server, which it would contact by itself.
func TestInstallFromAPageAsksOnceMore(t *testing.T) {
	var ran [][]string
	oldRun, oldStart, oldAdmin := setupRun, setupStart, startedAsAdministrator
	t.Cleanup(func() { setupRun, setupStart, startedAsAdministrator = oldRun, oldStart, oldAdmin })
	setupRun = func(_ context.Context, _ io.Writer, _ string, args ...string) error {
		ran = append(ran, args)
		return nil
	}
	setupStart = func(_ string, args ...string) error { ran = append(ran, args); return nil }
	startedAsAdministrator = func() bool { return false }
	for _, c := range []struct {
		version, origin string
		ask             bool
		want            []string
	}{
		{"0.13.0", "https://sync.example.org", true, []string{"gui", "--ask", "sync.example.org"}},
		{"0.12.0", "https://sync.example.org", true, []string{"gui"}},
		{"0.13.0", "https://sync.example.org", false, []string{"gui", "--server", "https://sync.example.org"}},
	} {
		ran = nil
		if err := openInstalled(context.Background(), &setup.Result{Exe: "/x/foxsync", Version: c.version}, c.origin, c.ask, io.Discard); err != nil {
			t.Fatal(err)
		}
		if len(ran) != 2 || !slices.Equal(ran[1], c.want) {
			t.Errorf("%+v: %q", c, ran)
		}
	}
	// started as administrator nothing is opened, and it says what to do
	ran = nil
	startedAsAdministrator = func() bool { return true }
	err := openInstalled(context.Background(), &setup.Result{Exe: "/x/foxsync", Version: "0.13.0"}, "https://a.example.org", true, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "Start menu") || len(ran) != 0 {
		t.Error(err, ran)
	}
	startedAsAdministrator = func() bool { return false }
	setupRun = func(context.Context, io.Writer, string, ...string) error { return os.ErrPermission }
	if err := openInstalled(context.Background(), &setup.Result{Exe: "/x/foxsync", Version: "0.13.0"}, "https://a.example.org", true, io.Discard); err == nil {
		t.Error("a page that did not open is silent")
	}
}

// `gui --ask` shows the question and saves nothing.
func TestGuiAskSavesNothing(t *testing.T) {
	t.Setenv("FOXSYNC_HOME", t.TempDir())
	t.Setenv("FOXSYNC_NO_BROWSER", "1")
	for _, bad := range []string{"localhost", "a.example.org/x", "https://a.example.org"} {
		if _, err := runFoxsync(t, "gui", "--ask", bad); err == nil {
			t.Error("accepted", bad)
		}
	}
}

// foxsync 0.12 only prints its help when started without a command: the starter opens its page instead.
func TestStarterOpensTheWindowOfAnOldOwnCopy(t *testing.T) {
	if runtime.GOOS == "windows" || platform.Elevated() {
		t.Skip("a shell script as the own copy; root is never handed over")
	}
	fakeStarter(t)
	home := t.TempDir()
	t.Setenv("FOXSYNC_HOME", home)
	ran := filepath.Join(t.TempDir(), "ran")
	for version, want := range map[string]string{"0.12.0-b.7": "gui\n", "0.13.0-b.1": "\n"} {
		ownCopy(t, home, "#!/bin/sh\n[ \"$1\" = version ] && { echo 'foxsync "+version+" (x)'; exit 0; }\necho \"$@\" > "+ran+"\n")
		if _, handed := handOver(nil); !handed {
			t.Fatal(version, "not handed over")
		}
		if got, err := os.ReadFile(ran); err != nil || string(got) != want {
			t.Fatalf("%s was started with %q, want %q (%v)", version, got, want, err)
		}
	}
}
