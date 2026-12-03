package discover

import (
	"database/sql"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// ownerRoot builds the exact shape of a real Firefox 160 profile root with a profile group: the launcher has
// StoreID= and ShowSelector=1 on its [ProfileN] section (not in [General]), a second group member exists only in
// the store, the store is in WAL mode with -shm and an empty -wal, and two classic profiles sit in profiles.ini.
func ownerRoot(t *testing.T) (root, store string) {
	t.Helper()
	root = t.TempDir()
	for _, d := range []string{"u3uffnqd.default-release-1792869156048", "wVodvJfn.Profile 1", "5ebs9x6k.User", "5dv0jcks.Admin-desk", "q88fw1p6.default"} {
		if err := os.Mkdir(filepath.Join(root, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{"u3uffnqd.default-release-1792869156048", "wVodvJfn.Profile 1"} {
		os.WriteFile(filepath.Join(root, d, "prefs.js"), []byte("user_pref(\"toolkit.profiles.storeID\", \"bbdb26b3\");\n"), 0o600)
	}
	for _, d := range []string{"5ebs9x6k.User", "5dv0jcks.Admin-desk"} { // created by foxsync's old code: no storeID
		os.WriteFile(filepath.Join(root, d, "times.json"), []byte("{}"), 0o600)
	}
	ini := "[General]\nStartWithLastProfile=1\nVersion=2\n\n[Profile0]\nName=default-release\nIsRelative=1\nPath=u3uffnqd.default-release-1792869156048\nStoreID=bbdb26b3\nShowSelector=1\n\n[Profile3]\nName=User\nIsRelative=1\nPath=5ebs9x6k.User\n\n[Install4F96D1932A9F858E]\nDefault=u3uffnqd.default-release-1792869156048\nLocked=1\n\n[Profile2]\nName=Admin desk\nIsRelative=1\nPath=5dv0jcks.Admin-desk\n\n[Profile1]\nName=default\nIsRelative=1\nPath=q88fw1p6.default\nDefault=1\n"
	if err := os.WriteFile(filepath.Join(root, "profiles.ini"), []byte(ini), 0o644); err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(root, "Profile Groups"), 0o755)
	store = filepath.Join(root, "Profile Groups", "bbdb26b3.sqlite")
	db, err := sql.Open("sqlite", "file:"+store)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`PRAGMA journal_mode=WAL`,
		`CREATE TABLE Profiles (id INTEGER PRIMARY KEY, path TEXT NOT NULL UNIQUE, name TEXT NOT NULL, avatar TEXT NOT NULL, themeId TEXT NOT NULL, themeFg TEXT NOT NULL, themeBg TEXT NOT NULL)`,
		`CREATE TABLE SharedPrefs (id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, value BLOB, isBoolean INTEGER)`,
		`INSERT INTO Profiles (path,name,avatar,themeId,themeFg,themeBg) VALUES ('u3uffnqd.default-release-1792869156048','Original profile','book','default','rgb(251,251,254)','rgb(28,27,34)')`,
		`INSERT INTO Profiles (path,name,avatar,themeId,themeFg,themeBg) VALUES ('wVodvJfn.Profile 1','Alice admin','briefcase','default','rgb(251,251,254)','rgb(28,27,34)')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close() // the last connection removes -wal/-shm; Firefox leaves them behind
	os.WriteFile(store+"-wal", nil, 0o644)
	os.WriteFile(store+"-shm", make([]byte, 32768), 0o644)
	return root, store
}

func storeNames(t *testing.T, store string) map[string]string {
	t.Helper()
	rows, err := readStore(store)
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]string{}
	for _, r := range rows {
		m[r.path] = r.name
	}
	return m
}

func TestStoreDetectedFromProfileSectionStoreID(t *testing.T) {
	root, _ := ownerRoot(t)
	if id := StoreOf(root); id != "bbdb26b3" {
		t.Fatalf("StoreOf = %q", id)
	}
	// without any StoreID in the ini the launcher's prefs.js still reveals the store (and the file scan too)
	b, _ := os.ReadFile(filepath.Join(root, "profiles.ini"))
	os.WriteFile(filepath.Join(root, "profiles.ini"), []byte(strings.ReplaceAll(string(b), "StoreID=bbdb26b3\n", "")), 0o644)
	if id := StoreOf(root); id != "bbdb26b3" {
		t.Fatalf("without StoreID= in the ini: %q", id)
	}
	// a store id in the ini whose file is gone is no store
	os.Remove(filepath.Join(root, "Profile Groups", "bbdb26b3.sqlite"))
	if id := StoreOf(root); id != "" {
		t.Fatalf("file gone: %q", id)
	}
}

func TestRegisterNewInOwnersRootGoesToTheStoreOnly(t *testing.T) {
	root, store := ownerRoot(t)
	nd := filepath.Join(root, "aaaa1111.New-one")
	os.Mkdir(nd, 0o700)
	iniBefore, _ := os.ReadFile(filepath.Join(root, "profiles.ini"))
	if err := RegisterNew(root, "New one", "aaaa1111.New-one", "t1"); err != nil {
		t.Fatal(err)
	}
	got := storeNames(t, store)
	if got["aaaa1111.New-one"] != "New one" || len(got) != 3 {
		t.Fatalf("store rows: %v", got)
	}
	if b, _ := os.ReadFile(filepath.Join(nd, "prefs.js")); !strings.Contains(string(b), `user_pref("toolkit.profiles.storeID", "bbdb26b3");`) {
		t.Fatalf("prefs.js: %q", b)
	}
	if after, _ := os.ReadFile(filepath.Join(root, "profiles.ini")); string(after) != string(iniBefore) {
		t.Fatalf("profiles.ini must stay untouched when the root has a store:\n%s", after)
	}
	// avatar: a not yet used one from Firefox's list, theme copied
	db, _ := sql.Open("sqlite", "file:"+store)
	defer db.Close()
	var av, th string
	db.QueryRow(`SELECT avatar, themeId FROM Profiles WHERE name='New one'`).Scan(&av, &th)
	if av == "book" || av == "briefcase" || av == "" || th != "default" {
		t.Fatalf("avatar/theme: %q %q", av, th)
	}
	// discovery finds the store-only member, in the group, and nothing is flagged
	var found bool
	for _, p := range readRoot(Root{Path: root, Family: Firefox}) {
		if p.Path == nd {
			found = true
			if p.Group != "bbdb26b3" || p.NotInSwitcher || p.Unregistered {
				t.Fatalf("member: %+v", p)
			}
		}
	}
	if !found {
		t.Fatal("store-only member not discovered")
	}
	if err := RegisterNew(root, "New one", "aaaa1111.New-one", "t2"); err == nil {
		t.Fatal("a taken name must be refused")
	}
	// a root without a store keeps the classic ini registration
	plain := t.TempDir()
	os.WriteFile(filepath.Join(plain, "profiles.ini"), []byte("[General]\nVersion=2\n"), 0o644)
	if err := RegisterNew(plain, "P", "x.P", "t"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(plain, "profiles.ini")); !strings.Contains(string(b), "Name=P") {
		t.Fatal("not in profiles.ini")
	}
}

func TestAddToSwitcherRepairsIniOnlyProfiles(t *testing.T) {
	root, store := ownerRoot(t)
	ps := readRoot(Root{Path: root, Family: Firefox})
	flagged := map[string]bool{}
	for _, p := range ps {
		if p.NotInSwitcher {
			flagged[p.Name] = true
		}
	}
	if !flagged["User"] || !flagged["Admin desk"] || flagged["default-release"] || flagged["Alice admin"] {
		t.Fatalf("flags: %v", flagged)
	}
	res, err := AddToSwitcher(root, filepath.Join(root, "5ebs9x6k.User"), "r1")
	if err != nil {
		t.Fatal(err)
	}
	if res.StoreBackup == "" || res.IniBackup == "" || res.IniKept != "" {
		t.Fatalf("result: %+v", res)
	}
	if _, err := os.Stat(res.StoreBackup); err != nil {
		t.Fatal("no store backup")
	}
	if got := storeNames(t, store); got["5ebs9x6k.User"] != "User" {
		t.Fatalf("rows: %v", got)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "5ebs9x6k.User", "prefs.js")); !strings.Contains(string(b), `"bbdb26b3"`) {
		t.Fatal("storeID pref missing")
	}
	ini, _ := os.ReadFile(filepath.Join(root, "profiles.ini"))
	if strings.Contains(string(ini), "5ebs9x6k.User") || !strings.Contains(string(ini), "StoreID=bbdb26b3") || !strings.Contains(string(ini), "Path=q88fw1p6.default") {
		t.Fatalf("ini:\n%s", ini)
	}
	// contiguous numbering after the removal
	for _, n := range []string{"[Profile0]", "[Profile1]", "[Profile2]"} {
		if !strings.Contains(string(ini), n) {
			t.Fatalf("not renumbered (%s):\n%s", n, ini)
		}
	}
	if strings.Contains(string(ini), "[Profile3]") {
		t.Fatalf("gap:\n%s", ini)
	}
	// still discovered once, in the group
	n := 0
	for _, p := range readRoot(Root{Path: root, Family: Firefox}) {
		if filepath.Base(p.Path) == "5ebs9x6k.User" {
			n++
			if p.Group != "bbdb26b3" || p.NotInSwitcher {
				t.Fatalf("after repair: %+v", p)
			}
		}
	}
	if n != 1 {
		t.Fatalf("discovered %d times", n)
	}
	// the default profile keeps its ini entry even when added
	if res, err := AddToSwitcher(root, filepath.Join(root, "q88fw1p6.default"), "r2"); err != nil || res.IniKept == "" || res.IniBackup != "" {
		t.Fatalf("default: %+v %v", res, err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "profiles.ini")); !strings.Contains(string(b), "Path=q88fw1p6.default") {
		t.Fatal("default entry was removed")
	}
	// refuses while the browser runs (profile lock held by this very process)
	os.Symlink("127.0.0.1:+"+strconv.Itoa(os.Getpid()), filepath.Join(root, "5dv0jcks.Admin-desk", "lock"))
	if _, err := AddToSwitcher(root, filepath.Join(root, "5dv0jcks.Admin-desk"), "r3"); err == nil || !strings.Contains(err.Error(), "in use") {
		t.Fatalf("running browser: %v", err)
	}
	if got := storeNames(t, store); got["5dv0jcks.Admin-desk"] != "" {
		t.Fatal("written although the browser runs")
	}
}
