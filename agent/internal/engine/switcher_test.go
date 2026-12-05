package engine

import (
	"database/sql"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"foxsync/internal/paths"
	"foxsync/internal/state"
)

// A synced profile that only profiles.ini lists (made by foxsync before 0.8.0) is added to Firefox's profile
// switcher by itself; an unsynced one is left alone; a running browser defers the repair.
func TestEnsureSwitcherFixesOnlySyncedProfiles(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".mozilla", "firefox")
	for _, d := range []string{"u3uffnqd.default-release", "5ebs9x6k.User", "7abcdefg.Other", "Profile Groups"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(root, "u3uffnqd.default-release", "prefs.js"), []byte("user_pref(\"toolkit.profiles.storeID\", \"bbdb26b3\");\n"), 0o600)
	os.WriteFile(filepath.Join(root, "5ebs9x6k.User", "times.json"), []byte("{}"), 0o600)
	os.WriteFile(filepath.Join(root, "7abcdefg.Other", "times.json"), []byte("{}"), 0o600)
	ini := "[General]\nStartWithLastProfile=1\nVersion=2\n\n[Profile0]\nName=default-release\nIsRelative=1\nPath=u3uffnqd.default-release\nStoreID=bbdb26b3\nShowSelector=1\nDefault=1\n\n[Profile1]\nName=User\nIsRelative=1\nPath=5ebs9x6k.User\n\n[Profile2]\nName=Other\nIsRelative=1\nPath=7abcdefg.Other\n"
	os.WriteFile(filepath.Join(root, "profiles.ini"), []byte(ini), 0o644)
	store := filepath.Join(root, "Profile Groups", "bbdb26b3.sqlite")
	db, err := sql.Open("sqlite", "file:"+store)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE Profiles (id INTEGER PRIMARY KEY, path TEXT NOT NULL UNIQUE, name TEXT NOT NULL, avatar TEXT NOT NULL, themeId TEXT NOT NULL, themeFg TEXT NOT NULL, themeBg TEXT NOT NULL)`,
		`CREATE TABLE SharedPrefs (id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, value BLOB, isBoolean INTEGER)`,
		`INSERT INTO Profiles (path,name,avatar,themeId,themeFg,themeBg) VALUES ('u3uffnqd.default-release','Original profile','book','default','rgb(251,251,254)','rgb(28,27,34)')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	user := filepath.Join(root, "5ebs9x6k.User")
	st := &state.State{Env: paths.Env{Home: home, ConfigDir: filepath.Join(home, "cfg"), DataDir: filepath.Join(home, "data")}}
	e := &Engine{St: st, Cfg: &state.Config{Mappings: []state.Mapping{{Path: user, Family: "firefox", LogicalID: "01HZZZZZZZZZZZZZZZZZZZZZZZ", LogicalName: "User"}}}}

	// browser running: nothing happens yet
	lock := filepath.Join(root, "u3uffnqd.default-release", "lock")
	if err := os.Symlink("127.0.0.1:+"+strconv.Itoa(os.Getpid()), lock); err != nil {
		t.Fatal(err)
	}
	if fixed, _, errs := e.EnsureSwitcher(); len(fixed) != 0 || len(errs) != 0 {
		t.Fatalf("while running: fixed=%v errs=%v", fixed, errs)
	}
	os.Remove(lock)

	fixed, _, errs := e.EnsureSwitcher()
	if len(errs) != 0 || len(fixed) != 1 || fixed[0].Name != "User" {
		t.Fatalf("fixed=%+v errs=%v", fixed, errs)
	}
	b, _ := os.ReadFile(filepath.Join(user, "prefs.js"))
	if !strings.Contains(string(b), "bbdb26b3") {
		t.Fatalf("storeID pref missing: %s", b)
	}
	ib, _ := os.ReadFile(filepath.Join(root, "profiles.ini"))
	if strings.Contains(string(ib), "Name=User") || !strings.Contains(string(ib), "Name=Other") {
		t.Fatalf("ini: User entry must go, Other (not synced) must stay:\n%s", ib)
	}
	// second pass: nothing left to do
	if fixed, _, errs := e.EnsureSwitcher(); len(fixed) != 0 || len(errs) != 0 {
		t.Fatalf("second pass: fixed=%v errs=%v", fixed, errs)
	}
}
