//go:build !windows

package desktop

import (
	"os"
	"path/filepath"
	"testing"

	"foxsync/internal/paths"
)

func TestOneMenuEntry(t *testing.T) {
	home := t.TempDir()
	env := paths.Env{Home: home, DataDir: filepath.Join(home, ".local/share/foxsync"), XDGConfig: filepath.Join(home, ".config")}
	exe := filepath.Join(home, ".local/bin/foxsync")
	present := false
	old := starterEntry
	starterEntry = func() bool { return present }
	t.Cleanup(func() { starterEntry = old })
	entry, marker := appEntryPath(env), filepath.Join(env.DataDir, starterMarker)
	there := func(p string) bool { _, err := os.Lstat(p); return err == nil }
	menu := func(optedOut bool) {
		t.Helper()
		if _, err := Menu(env, exe, optedOut); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Install(env, exe, false); err != nil || !there(entry) {
		t.Fatal("no entry after install", err)
	}

	present = true
	menu(false)
	if there(entry) || !there(marker) || !there(linkEntryPath(env)) || !there(trayAutostartPath(env)) {
		t.Fatal("with the computer's entry: only the menu entry goes")
	}
	// neither a repair nor install-desktop brings it back
	if _, err := Ensure(env, exe, false); err != nil || there(entry) {
		t.Fatal("Ensure made it again", err)
	}
	if _, err := Install(env, exe, false); err != nil || there(entry) {
		t.Fatal("Install made it again", err)
	}
	// the computer's one goes: ours is back, also for a person who switched automatic desktop entries off
	present = false
	menu(true)
	if !there(entry) || there(marker) {
		t.Fatal("not put back")
	}

	// the note cannot be written: the entry stays
	present = true
	if err := os.Mkdir(marker, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Menu(env, exe, false); err == nil || !there(entry) {
		t.Fatal("removed without a note", err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}

	// an entry the person changed stays
	if err := os.WriteFile(entry, []byte(AppEntryText(exe)+"# mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	menu(false)
	if !there(entry) {
		t.Fatal("a changed entry was removed")
	}

	// it cannot be written back: the note stays and the next time does it
	menu(false)
	if err := os.Remove(entry); err != nil {
		t.Fatal(err)
	}
	if err := note(env, marker); err != nil {
		t.Fatal(err)
	}
	present = false
	apps := filepath.Dir(entry)
	if err := os.Rename(apps, apps+".aside"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(apps, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Menu(env, exe, false); err == nil || !there(marker) {
		t.Fatal("the note went although nothing was written", err)
	}
	if err := os.Remove(apps); err != nil {
		t.Fatal(err)
	}
	menu(false)
	if !there(entry) || there(marker) {
		t.Fatal("not put back the second time")
	}

	// switched off by the person, never taken away here: nothing is made
	if err := os.Remove(entry); err != nil {
		t.Fatal(err)
	}
	menu(true)
	if there(entry) {
		t.Fatal("made although switched off")
	}
}
