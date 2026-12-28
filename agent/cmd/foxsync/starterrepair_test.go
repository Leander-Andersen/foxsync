package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"foxsync/internal/health"
	"foxsync/internal/platform"
	"foxsync/internal/setup"
)

func TestLookAtOwnAndDecide(t *testing.T) {
	old := installedVersion
	t.Cleanup(func() { installedVersion = old })
	// a "program" here is a file holding the version it answers with
	installedVersion = func(p string) string { b, _ := os.ReadFile(p); return string(b) }
	const starter = "0.13.0-b.3"
	for _, c := range []struct {
		name, console, gui  string // "-" is no file, "" one that does not run
		broken, older       bool
		version             string
		menu, repair, other starterStep
	}{
		{"healthy", starter, starter, false, false, starter, handOverNow, repairWindow, handOverNow},
		{"newer than the starter", "0.13.0", "0.13.0", false, false, "0.13.0", handOverNow, repairWindow, handOverNow},
		{"older", "0.13.0-b.1", "0.13.0-b.1", false, true, "0.13.0-b.1", updateWindow, repairWindow, handOverNow},
		{"console taken away", "-", starter, true, false, starter, repairWindow, repairWindow, handOverNow},
		{"window program taken away", starter, "-", true, false, starter, repairWindow, repairWindow, handOverNow},
		{"one does not run", "", starter, true, false, starter, repairWindow, repairWindow, handOverNow},
		{"two versions", "0.13.0-b.1", starter, true, false, starter, repairWindow, repairWindow, handOverNow},
		{"nothing runs", "", "", true, false, "", setupWindow, setupWindow, handOverNow},
		{"no copy", "-", "-", false, false, "", handOverNow, setupWindow, handOverNow},
	} {
		dir := t.TempDir()
		for name, v := range map[string]string{"foxsync.exe": c.console, platform.GUIName: c.gui} {
			if v != "-" {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(v), 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
		own := lookAtOwn(dir, starter)
		if (own.broken != "") != c.broken || own.older != c.older || own.version != c.version {
			t.Errorf("%s: %+v", c.name, own)
		}
		for args, want := range map[string]starterStep{"": c.menu, "gui": c.menu, "repair": c.repair, "status": c.other} {
			var a []string
			if args != "" {
				a = []string{args}
			}
			if got := starterDecides(a, own, true, "", starter); got != want {
				t.Errorf("%s, %q: step %d, want %d", c.name, args, got, want)
			}
		}
		if got := starterDecides(nil, own, true, starter, starter); c.older && got != handOverNow {
			t.Errorf("%s: asked twice (step %d)", c.name, got)
		}
		if got := starterDecides([]string{"repair"}, own, false, "", starter); got != setupWindow {
			t.Errorf("%s, not connected: step %d", c.name, got)
		}
	}
}

func TestRepairAndUpdateWords(t *testing.T) {
	var said setup.Notice
	if err := repairSaid(health.Report{Level: health.OK}, []string{"Program files put back"}, nil); !errors.As(err, &said) ||
		string(said) != "Your foxsync works. Done: Program files put back." {
		t.Errorf("repaired: %v", err)
	}
	if err := repairSaid(health.Report{Level: health.Broken}, nil, nil); errors.As(err, &said) || err == nil {
		t.Errorf("still broken must stay an error: %v", err)
	}
	if err := repairSaid(health.Report{}, nil, errors.New("not set up")); err == nil || err.Error() != "not set up" {
		t.Errorf("could not start: %v", err)
	}
	oldV, oldRun := installedVersion, runUpdate
	t.Cleanup(func() { installedVersion, runUpdate = oldV, oldRun })
	for _, c := range []struct {
		after  string
		err    error
		notice bool
	}{{"2.0.0", nil, true}, {"1.0.0", nil, true}, {"1.0.0", errors.New("exit 1"), false}} {
		installedVersion = func(string) string { return c.after }
		runUpdate = func(string) (string, error) { return "a\nfoxsync: could not reach the server\n", c.err }
		if err := updateOwn("x", "1.0.0", func(string) {}); errors.As(err, &said) != c.notice {
			t.Errorf("%+v: %v", c, err)
		}
	}
}
