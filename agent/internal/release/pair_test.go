package release

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// foxsync.exe was copied by hand: there is no foxsyncw.exe beside it. The update must still go through and create it.
func TestApplyWindowsWithoutExistingCompanion(t *testing.T) {
	u, f, dir := winSetup(t)
	if err := os.Remove(filepath.Join(dir, "foxsyncw.exe")); err != nil {
		t.Fatal(err)
	}
	u.Server = serveWindows(t, f, mz("new-console"), mz("new-gui"), false)
	m, err := u.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := u.Apply(context.Background(), m, false); err != nil {
		t.Fatal(err)
	}
	if content(t, filepath.Join(dir, "foxsyncw.exe")) != string(mz("new-gui")) || content(t, filepath.Join(dir, "foxsync.exe")) != string(mz("new-console")) {
		t.Fatal("pair not installed")
	}
	if _, err := os.Stat(filepath.Join(dir, "foxsyncw.exe.prev")); err == nil {
		t.Fatal("there was no old window-less program to keep")
	}
	// the next update (now both exist) and a rollback work as for any pair
	if _, err := u.Rollback(); err != nil {
		t.Fatal(err)
	}
	if content(t, filepath.Join(dir, "foxsync.exe")) != string(mz("old-console")) {
		t.Fatal("rollback of the console program")
	}
}

func TestSwapWithNoOldFileHasNoPrevAndCanBeUndone(t *testing.T) {
	for name, swap := range map[string]func(string, string, func()) (string, error){"link": swapByLink, "rename": swapByRename} {
		d := t.TempDir()
		exe, tmp := filepath.Join(d, "foxsyncw.exe"), filepath.Join(d, ".new")
		os.WriteFile(tmp, mz("new"), 0o755)
		prev, err := swap(tmp, exe, func() {})
		if err != nil || prev != "" {
			t.Fatalf("%s: %q %v", name, prev, err)
		}
		if content(t, exe) != string(mz("new")) {
			t.Fatalf("%s: not installed", name)
		}
		if err := undoSwap(prev, exe, restorePrev); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, err := os.Stat(exe); err == nil {
			t.Fatalf("%s: undo must take the new file away again", name)
		}
	}
}

// A crash between the two swaps, or a rollback without a .prev for the window-less program, leaves a marker that is not
// the target version: the next update run reinstalls both programs even though foxsync.exe already reports the version.
func TestPairMarkerMakesTheNextUpdateRepairTheSet(t *testing.T) {
	u, f, dir := winSetup(t)
	u.Server = serveWindows(t, f, mz("new-console"), mz("new-gui"), false)
	u.Current = "0.0.2" // the version of the manifest: Compare says "already current"
	m, err := u.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	res, err := u.Apply(context.Background(), m, false)
	if err != nil || res.Updated {
		t.Fatalf("no marker: nothing to do, got %+v %v", res, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "foxsync.pair"), []byte("updating\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if res, err = u.Apply(context.Background(), m, false); err != nil || !res.Updated {
		t.Fatalf("marker left by a crash: must repair, got %+v %v", res, err)
	}
	for name, want := range map[string]string{"foxsync.exe": "new-console", "foxsyncw.exe": "new-gui"} {
		if content(t, filepath.Join(dir, name)) != string(mz(want)) {
			t.Errorf("%s not repaired", name)
		}
	}
	if content(t, filepath.Join(dir, "foxsync.pair")) != "0.0.2\n" {
		t.Fatal("a complete update records the version")
	}
	if res, err = u.Apply(context.Background(), m, false); err != nil || res.Updated {
		t.Fatalf("repaired: nothing more to do, got %+v %v", res, err)
	}
}

func TestCleanOldRemovesLeftovers(t *testing.T) {
	d := t.TempDir()
	for _, n := range []string{"foxsync.exe.old-1", "foxsyncw.exe.old-22", "foxsync.exe", "foxsync.exe.prev"} {
		os.WriteFile(filepath.Join(d, n), nil, 0o644)
	}
	cleanOld(d)
	for n, gone := range map[string]bool{"foxsync.exe.old-1": true, "foxsyncw.exe.old-22": true, "foxsync.exe": false, "foxsync.exe.prev": false} {
		if _, err := os.Stat(filepath.Join(d, n)); (err != nil) != gone {
			t.Errorf("%s: gone=%v want %v", n, err != nil, gone)
		}
	}
}

func TestLinuxRollbackLeavesNoPairMarker(t *testing.T) {
	u, _, exe, done := setup(t, nil, "0.0.1")
	defer done()
	os.WriteFile(exe+".prev", elf("old"), 0o755)
	if _, err := u.Rollback(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(exe), "foxsync.pair")); err == nil {
		t.Fatal("the pair marker is a Windows thing")
	}
}

func TestRollbackChecksTheWindowlessProgramAgainstTheFloorToo(t *testing.T) {
	d := t.TempDir()
	exe, gui := filepath.Join(d, "foxsync"), filepath.Join(d, "foxsyncw.exe")
	writeProg(t, exe, "0.11.0")
	writeProg(t, gui, "0.11.0")
	writeProg(t, exe+".prev", "0.10.9")
	writeProg(t, gui+".prev", "0.10.0") // below the floor although the console one is fine
	u := &Updater{Exe: exe, Current: "0.11.0", Floor: func() string { return "0.10.9" }}
	if _, err := u.Rollback(); err == nil || !strings.Contains(err.Error(), "foxsyncw.exe.prev") {
		t.Fatalf("got %v", err)
	}
	if content(t, exe) != string(script(t, "0.11.0")) || content(t, gui) != string(script(t, "0.11.0")) {
		t.Fatal("nothing may change when the rollback is refused")
	}
	writeProg(t, gui+".prev", "0.10.9")
	if _, err := u.Rollback(); err != nil {
		t.Fatal(err)
	}
	if content(t, gui) != string(script(t, "0.10.9")) {
		t.Fatal("window-less program not restored")
	}
}

func TestRollbackIsRefusedWhileAnUpdateWasInterrupted(t *testing.T) {
	d := t.TempDir()
	exe := filepath.Join(d, "foxsync")
	writeProg(t, exe, "0.11.0")
	writeProg(t, exe+".prev", "0.10.9")
	os.WriteFile(filepath.Join(d, "foxsync.pair"), []byte("updating\n"), 0o644)
	u := &Updater{Exe: exe, Current: "0.11.0"}
	if _, err := u.Rollback(); err == nil || !strings.Contains(err.Error(), "interrupted") {
		t.Fatalf("got %v", err)
	}
	if content(t, exe) != string(script(t, "0.11.0")) {
		t.Fatal("refused rollback changed the program")
	}
	os.WriteFile(filepath.Join(d, "foxsync.pair"), []byte("0.11.0\n"), 0o644)
	if _, err := u.Rollback(); err != nil {
		t.Fatalf("a complete pair rolls back: %v", err)
	}
}

// The CLI and the daemon ask Assess first and only call Apply when it says to install: a broken pair at the current
// version must therefore be an install there, or it is never repaired (found on Windows: "up to date" with foxsyncw.exe
// missing and the marker at "updating"). A missing window-less program next to a marker counts as broken too.
func TestAssessReportsABrokenPairAsAnInstall(t *testing.T) {
	u, f, dir := winSetup(t)
	u.Server = serveWindows(t, f, mz("new-console"), mz("new-gui"), false)
	u.Current = "0.0.2"
	m, err := u.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if a, err := u.Assess(m); err != nil || a.Action != ActUpToDate || a.Repair {
		t.Fatalf("no marker: up to date, got %+v %v", a, err)
	}
	marker := filepath.Join(dir, "foxsync.pair")
	os.WriteFile(marker, []byte("updating\n"), 0o644)
	a, err := u.Assess(m)
	if err != nil || !a.Installs() || !a.Repair {
		t.Fatalf("marker at updating: must install, got %+v %v", a, err)
	}
	if !strings.Contains(a.Summary(), "0.0.2") {
		t.Fatalf("summary: %q", a.Summary())
	}
	os.WriteFile(marker, []byte("0.0.2\n"), 0o644)
	os.Remove(filepath.Join(dir, "foxsyncw.exe"))
	if a, err = u.Assess(m); err != nil || a.Action != ActUpToDate {
		t.Fatalf("the background sync must leave a removed program alone, got %+v %v", a, err)
	}
	u.Restore = true
	if a, err = u.Assess(m); err != nil || !a.Installs() {
		t.Fatalf("window-less program missing: must install, got %+v %v", a, err)
	}
	res, err := u.Apply(context.Background(), m, false)
	if err != nil || !res.Updated || content(t, filepath.Join(dir, "foxsyncw.exe")) != string(mz("new-gui")) {
		t.Fatalf("not repaired: %+v %v", res, err)
	}
	if a, err = u.Assess(m); err != nil || a.Action != ActUpToDate {
		t.Fatalf("repaired: up to date again, got %+v %v", a, err)
	}
}

// A fresh install has no pair marker. When an antivirus program removed foxsyncw.exe, foxsync update (Restore) puts it
// back although foxsync.exe is at the target version; the background sync (no Restore) leaves it.
func TestUpdatePutsARemovedWindowlessProgramBackWithoutAMarker(t *testing.T) {
	u, f, dir := winSetup(t)
	u.Server = serveWindows(t, f, mz("new-console"), mz("new-gui"), false)
	u.Current = "0.0.2"
	m, err := u.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	gui := filepath.Join(dir, "foxsyncw.exe")
	if err := os.Remove(gui); err != nil {
		t.Fatal(err)
	}
	if a, err := u.Assess(m); err != nil || a.Action != ActUpToDate {
		t.Fatalf("the background sync: %+v %v", a, err)
	}
	u.Restore = true
	if a, err := u.Assess(m); err != nil || !a.Installs() || !a.Repair {
		t.Fatalf("asked by the user: %+v %v", a, err)
	}
	if res, err := u.Apply(context.Background(), m, false); err != nil || !res.Updated || content(t, gui) != string(mz("new-gui")) {
		t.Fatalf("not put back: %+v %v", res, err)
	}
}

// A repair that does not hold (the marker cannot be written, or antivirus takes foxsyncw.exe away again) must be an
// error, not "updated": the daemon restarts after an update and would otherwise repair, restart and repair forever.
func TestRepairThatDoesNotHoldIsAnError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes read-only files")
	}
	u, f, dir := winSetup(t)
	u.Server = serveWindows(t, f, mz("new-console"), mz("new-gui"), false)
	u.Current = "0.0.2"
	m, err := u.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "foxsync.pair")
	os.WriteFile(marker, []byte("rolled back\n"), 0o444)
	t.Cleanup(func() { os.Chmod(marker, 0o644) })
	res, err := u.Apply(context.Background(), m, false)
	if err == nil || res.Updated {
		t.Fatalf("a repair that did not hold must fail, got %+v %v", res, err)
	}
}
