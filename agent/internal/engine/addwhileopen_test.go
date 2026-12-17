package engine

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"foxsync/internal/paths"
	"foxsync/internal/state"
)

// addOpenRoot builds a Firefox root with a Profile Groups store (withStore) or a plain profiles.ini, one running
// browser (a live lock in the "Original" profile) and one idle profile "Shop". The returned release ends the "run".
func addOpenRoot(t *testing.T, withStore bool) (e *Engine, root, shop string, release func()) {
	t.Helper()
	home := t.TempDir()
	root = ffRoot(t, home)
	orig := filepath.Join(root, "u3uffnqd.default-release")
	shop = filepath.Join(root, "5ebs9x6k.Shop")
	for _, d := range []string{orig, shop} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(d, "times.json"), []byte("{}"), 0o600)
	}
	ini := "[General]\nStartWithLastProfile=1\nVersion=2\n\n[Profile0]\nName=default-release\nIsRelative=1\nPath=u3uffnqd.default-release\nDefault=1\n\n[Profile1]\nName=Shop\nIsRelative=1\nPath=5ebs9x6k.Shop\n"
	if withStore {
		ini = strings.Replace(ini, "Default=1\n", "StoreID=bbdb26b3\nShowSelector=1\nDefault=1\n", 1)
		os.WriteFile(filepath.Join(orig, "prefs.js"), []byte("user_pref(\"toolkit.profiles.storeID\", \"bbdb26b3\");\n"), 0o600)
		if err := os.MkdirAll(filepath.Join(root, "Profile Groups"), 0o700); err != nil {
			t.Fatal(err)
		}
		db, err := sql.Open("sqlite", "file:"+filepath.Join(root, "Profile Groups", "bbdb26b3.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range []string{
			`CREATE TABLE Profiles (id INTEGER PRIMARY KEY, path TEXT NOT NULL UNIQUE, name TEXT NOT NULL, avatar TEXT NOT NULL, themeId TEXT NOT NULL, themeFg TEXT NOT NULL, themeBg TEXT NOT NULL)`,
			`CREATE TABLE SharedPrefs (id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, value BLOB, isBoolean INTEGER)`,
			`INSERT INTO Profiles (path,name,avatar,themeId,themeFg,themeBg) VALUES ('u3uffnqd.default-release','Original profile','book','default','rgb(251,251,254)','rgb(28,27,34)')`,
			`INSERT INTO Profiles (path,name,avatar,themeId,themeFg,themeBg) VALUES ('5ebs9x6k.Shop','Shop','star','default','rgb(251,251,254)','rgb(28,27,34)')`,
		} {
			if _, err := db.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
		db.Close()
	}
	os.WriteFile(filepath.Join(root, "profiles.ini"), []byte(ini), 0o644)
	st := &state.State{Env: paths.Env{Home: home, ConfigDir: filepath.Join(home, "cfg"), DataDir: filepath.Join(home, "data")}}
	e = &Engine{St: st, Cfg: &state.Config{}}
	if err := st.SaveConfig(e.Cfg); err != nil {
		t.Fatal(err)
	}
	release = holdProfileOpen(t, orig)
	t.Cleanup(release)
	return e, root, shop, release
}

// Adding a profile works while the browser runs in the root (it keeps added entries: DESIGN section 54), in a root
// with a Profile Groups store and in a plain one; the new folder is marked as made by foxsync.
func TestCreateEmptyProfileWhileBrowserRuns(t *testing.T) {
	for _, withStore := range []bool{true, false} {
		e, root, _, _ := addOpenRoot(t, withStore)
		res, err := e.CreateEmptyProfile("firefox", "Work", "")
		if err != nil {
			t.Fatalf("store=%v: %v", withStore, err)
		}
		if _, err := os.Stat(res.Path); err != nil {
			t.Fatal(err)
		}
		ini, _ := os.ReadFile(filepath.Join(root, "profiles.ini"))
		if withStore {
			db, err := sql.Open("sqlite", "file:"+filepath.Join(root, "Profile Groups", "bbdb26b3.sqlite")+"?mode=ro")
			if err != nil {
				t.Fatal(err)
			}
			var n int
			db.QueryRow(`SELECT count(*) FROM Profiles WHERE name='Work'`).Scan(&n)
			db.Close()
			if n != 1 {
				t.Fatalf("store row missing")
			}
			if b, _ := os.ReadFile(filepath.Join(res.Path, "prefs.js")); !strings.Contains(string(b), "bbdb26b3") {
				t.Fatalf("storeID pref missing: %s", b)
			}
		} else if !strings.Contains(string(ini), "Name=Work") {
			t.Fatalf("profiles.ini entry missing:\n%s", ini)
		}
		found := false
		for _, w := range res.Warnings {
			if strings.Contains(w, "may need a restart of Firefox") {
				found = true
			}
		}
		if !found {
			t.Fatalf("no restart note: %v", res.Warnings)
		}
		cfg, err := e.St.LoadConfig()
		if err != nil || !cfg.Owns(res.Path) {
			t.Fatalf("new folder not marked owned (%v)", err)
		}
	}
}

// RegisterStray (a folder that dropped out of the list) is an add too; the folder itself must not be open.
func TestRegisterStrayWhileBrowserRuns(t *testing.T) {
	e, root, _, _ := addOpenRoot(t, false)
	stray := filepath.Join(root, "abcd1234.Alice")
	os.MkdirAll(stray, 0o700)
	os.WriteFile(filepath.Join(stray, "times.json"), []byte("{}"), 0o600)
	if _, err := e.RegisterStray(stray, ""); err != nil {
		t.Fatal(err)
	}
	ini, _ := os.ReadFile(filepath.Join(root, "profiles.ini"))
	if !strings.Contains(string(ini), "Path=abcd1234.Alice") {
		t.Fatalf("not registered:\n%s", ini)
	}
}

// Removing or rewriting list entries keeps the guard while a browser runs; adding a folder that is itself open is
// refused too.
func TestRemovalsStayRefusedWhileBrowserRuns(t *testing.T) {
	e, root, shop, _ := addOpenRoot(t, false)
	if _, err := e.DeleteLocalProfile(shop, "", false); err == nil || !strings.Contains(err.Error(), "Close Firefox first") {
		t.Fatalf("delete must be refused while Firefox runs: %v", err)
	}
	if _, err := os.Stat(shop); err != nil {
		t.Fatal("folder must not have moved:", err)
	}
	ini, _ := os.ReadFile(filepath.Join(root, "profiles.ini"))
	if !strings.Contains(string(ini), "Name=Shop") {
		t.Fatal("entry must stay")
	}
	e2, root2, _, _ := addOpenRoot(t, false)
	stray := filepath.Join(root2, "abcd1234.Alice")
	os.MkdirAll(stray, 0o700)
	rel := holdProfileOpen(t, stray)
	defer rel()
	if _, err := e2.RegisterStray(stray, ""); err == nil {
		t.Fatal("registering a folder that is open must be refused")
	}
}

// AddToSwitcher removes the duplicate profiles.ini entry, so it waits for the browser to close.
func TestAddToSwitcherStaysRefusedWhileBrowserRuns(t *testing.T) {
	e, root, shop, release := addOpenRoot(t, true)
	db, _ := sql.Open("sqlite", "file:"+filepath.Join(root, "Profile Groups", "bbdb26b3.sqlite"))
	db.Exec(`DELETE FROM Profiles WHERE name='Shop'`)
	db.Close()
	if _, _, err := e.AddToSwitcher(shop); err == nil {
		t.Fatal("expected refusal while the browser runs")
	}
	release()
	if _, _, err := e.AddToSwitcher(shop); err != nil {
		t.Fatal(err)
	}
}
