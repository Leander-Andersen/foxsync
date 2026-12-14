package service

import (
	"errors"
	"os"
	"runtime"
	"strings"
	"testing"

	"foxsync/internal/paths"
	"foxsync/internal/state"
)

// testExe is an absolute program path on this system; autoMethod is what Install picks by itself under FOXSYNC_HOME.
var testExe, autoMethod = func() (string, string) {
	if runtime.GOOS == "windows" {
		return `C:\Users\u\AppData\Local\foxsync\foxsync.exe`, Task
	}
	return "/home/u/.local/bin/foxsync", Autostart
}()

func linuxSchedulersOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("systemd units and autostart entries are Linux only")
	}
}

func ensureFixture(t *testing.T, enrolled bool) (*state.State, *int) {
	t.Helper()
	t.Setenv("FOXSYNC_HOME", t.TempDir())
	st, err := state.Open()
	if err != nil {
		t.Fatal(err)
	}
	if enrolled {
		if _, err := st.UpdateConfig(func(c *state.Config) error { c.Server, c.DeviceID = "https://example.invalid", "dev1"; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	started := 0
	oldProc, oldUnit := startProcess, startUnit
	startProcess = func(paths.Env, string) error { started++; return nil }
	startUnit = func() error { t.Error("systemctl must never run under FOXSYNC_HOME"); return errors.New("no") }
	t.Cleanup(func() { startProcess, startUnit = oldProc, oldUnit })
	return st, &started
}

func TestEnsureLeavesAliveAndUnenrolledAndPausedAlone(t *testing.T) {
	st, started := ensureFixture(t, false)
	if a, err := Ensure(st, testExe, nil); err != nil || a != ActionNotEnrolled {
		t.Fatalf("%q %v", a, err)
	}
	st2, started2 := ensureFixture(t, true)
	unlock, err := st2.TryLock("daemon.lock")
	if err != nil {
		t.Fatal(err)
	}
	if a, err := Ensure(st2, testExe, nil); err != nil || a != ActionRunning {
		t.Fatalf("%q %v", a, err)
	}
	unlock()
	if err := st2.SetUserPaused(true); err != nil {
		t.Fatal(err)
	}
	if a, err := Ensure(st2, testExe, nil); err != nil || a != ActionPaused {
		t.Fatalf("%q %v", a, err)
	}
	if *started != 0 || *started2 != 0 {
		t.Fatal("nothing may be started")
	}
	if InstalledMethod(st2.Env) != "" {
		t.Fatal("nothing may be installed")
	}
}

func TestEnsureInstallsOnceThenStartsDetached(t *testing.T) {
	st, started := ensureFixture(t, true)
	var log strings.Builder
	a, err := Ensure(st, testExe, &log)
	if err != nil || a != ActionStartedProc || *started != 1 {
		t.Fatalf("%q %v started=%d", a, err, *started)
	}
	if InstalledMethod(st.Env) != autoMethod { // FOXSYNC_HOME: the autostart entry (Linux), the task marker (Windows)
		t.Fatalf("installed: %q", InstalledMethod(st.Env))
	}
	if !strings.Contains(log.String(), "installed one") {
		t.Fatalf("log: %q", log.String())
	}
	log.Reset()
	if a, err := Ensure(st, testExe, &log); err != nil || a != ActionStartedProc || *started != 2 || strings.Contains(log.String(), "installed one") {
		t.Fatalf("second call must only start: %q %v %d %q", a, err, *started, log.String())
	}
}

func TestEnsureRespectsOptOutAndInstallClearsIt(t *testing.T) {
	st, started := ensureFixture(t, true)
	if err := SetOptOut(st.Env, "service", true); err != nil {
		t.Fatal(err)
	}
	if a, err := Ensure(st, testExe, nil); err != nil || a != ActionOptedOut || *started != 0 || InstalledMethod(st.Env) != "" {
		t.Fatalf("%q %v", a, err)
	}
	if err := SetOptOut(st.Env, "service", false); err != nil || OptOut(st.Env, "service") {
		t.Fatal("clearing the opt-out")
	}
	if err := SetOptOut(st.Env, "service", false); err != nil { // clearing twice is fine
		t.Fatal(err)
	}
}

func TestEnsureRefreshesAnOutdatedUnitButDoesNotRunSystemctl(t *testing.T) {
	linuxSchedulersOnly(t)
	st, started := ensureFixture(t, true)
	if _, err := Install(st.Env, "/old/place/foxsync", Options{Method: Systemd}); err != nil {
		t.Fatal(err)
	}
	if a, err := Ensure(st, testExe, nil); err != nil || a != ActionStartedProc || *started != 1 {
		t.Fatalf("%q %v", a, err)
	}
	b, err := os.ReadFile(unitPath(st.Env))
	if err != nil || string(b) != UnitText(testExe) {
		t.Fatalf("the unit must point at the running program: %s %v", b, err)
	}
}

func TestUnitStaysOnFailureOnly(t *testing.T) {
	// Restart=always would restart the clean exit of a second daemon that finds the lock taken (a detached or cron
	// daemon holds it) every RestartSec, forever; the tray / GUI check covers a daemon that ended cleanly.
	if !strings.Contains(UnitText(testExe), "Restart=on-failure") {
		t.Fatal("unit restart policy changed")
	}
}
