package release

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func installSetup(t *testing.T, badGUISum bool) (*Updater, *Manifest, string) {
	t.Helper()
	u, f, _ := winSetup(t)
	u.Exe = filepath.Join(t.TempDir(), "elsewhere.exe") // the running setup file: never what gets replaced
	u.Server = serveWindows(t, f, mz("new-console"), mz("new-gui"), badGUISum)
	m, err := u.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return u, m, filepath.Join(t.TempDir(), "foxsync")
}

func wantPair(t *testing.T, dir string, console, gui string) {
	t.Helper()
	if content(t, filepath.Join(dir, "foxsync.exe")) != string(mz(console)) || content(t, filepath.Join(dir, "foxsyncw.exe")) != string(mz(gui)) {
		t.Fatalf("programs are not %s and %s", console, gui)
	}
}

func TestInstallIntoFreshThenNothingThenRepair(t *testing.T) {
	u, m, dir := installSetup(t, false)
	ctx := context.Background()
	if r, err := u.InstallInto(ctx, m, dir); err != nil || !r.Updated || r.From != "" {
		t.Fatalf("fresh: %+v %v", r, err)
	}
	wantPair(t, dir, "new-console", "new-gui")
	if content(t, filepath.Join(dir, "foxsync.pair")) != m.Version+"\n" {
		t.Fatal("no pair marker")
	}
	if r, err := u.InstallInto(ctx, m, dir); err != nil || r.Updated {
		t.Fatalf("same version again: %+v %v", r, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "foxsync.exe.prev")); err == nil {
		t.Fatal("an unchanged install must keep no .prev over an older one")
	}
	if err := os.Remove(filepath.Join(dir, "foxsyncw.exe")); err != nil {
		t.Fatal(err)
	}
	if r, err := u.InstallInto(ctx, m, dir); err != nil || !r.Updated {
		t.Fatalf("repair of a missing program: %+v %v", r, err)
	}
	wantPair(t, dir, "new-console", "new-gui")
	os.WriteFile(filepath.Join(dir, "foxsync.exe"), mz("damaged"), 0o755)
	if r, err := u.InstallInto(ctx, m, dir); err != nil || !r.Updated {
		t.Fatalf("repair of a changed program: %+v %v", r, err)
	}
	wantPair(t, dir, "new-console", "new-gui")
}

func TestInstallIntoChangesNothingWhenADownloadIsWrong(t *testing.T) {
	u, m, dir := installSetup(t, true)
	if _, err := u.InstallInto(context.Background(), m, dir); err == nil {
		t.Fatal("a wrong checksum was installed")
	}
	left, _ := os.ReadDir(dir)
	if len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
}

func TestInstallIntoNeverInstallsAnOlderVersion(t *testing.T) {
	shellScripts(t)
	u, m, dir := installSetup(t, false)
	os.MkdirAll(dir, 0o755)
	newer := "#!/bin/sh\necho 'foxsync 9.9.9 (commit x)'\n"
	os.WriteFile(filepath.Join(dir, "foxsync.exe"), []byte(newer), 0o755)
	r, err := u.InstallInto(context.Background(), m, dir)
	if err != nil || r.Updated || r.From != "9.9.9" {
		t.Fatalf("%+v %v", r, err)
	}
	if content(t, filepath.Join(dir, "foxsync.exe")) != newer {
		t.Fatal("replaced by an older version")
	}
}

func TestInstallIntoBelowTheFloorOrAFolderThatCannotBeMade(t *testing.T) {
	u, m, dir := installSetup(t, false)
	u.Floor = func() string { return "5.0.0" }
	if _, err := u.InstallInto(context.Background(), m, dir); err == nil {
		t.Fatal("below the floor was installed")
	}
	u.Floor = nil
	file := filepath.Join(t.TempDir(), "file")
	os.WriteFile(file, nil, 0o600)
	if _, err := u.InstallInto(context.Background(), m, filepath.Join(file, "foxsync")); err == nil {
		t.Fatal("installed under a file")
	}
}
