package discover

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRenumberProfilesMiddleDeletionAndRegisterGap(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"a.one", "b.two", "c.three", "d.four"} {
		os.Mkdir(filepath.Join(root, d), 0o700)
	}
	ini := "[Profile0]\nName=one\nIsRelative=1\nPath=a.one\n\n[Profile1]\nName=two\nIsRelative=1\nPath=b.two\n\n[Profile2]\nName=three\nIsRelative=1\nPath=c.three\n\n[BackgroundTasksProfiles]\nMozillaBackgroundTask-X-backgroundupdate=x.y\n\n[General]\nStartWithLastProfile=1\n"
	os.WriteFile(filepath.Join(root, "profiles.ini"), []byte(ini), 0o644)
	if _, err := UnregisterProfile(root, filepath.Join(root, "b.two"), "s"); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(root, "profiles.ini"))
	g := string(got)
	for _, w := range []string{"[Profile0]\nName=one", "[Profile1]\nName=three", "[BackgroundTasksProfiles]\nMozillaBackgroundTask-X-backgroundupdate=x.y", "[General]"} {
		if !strings.Contains(g, w) {
			t.Fatalf("missing %q in\n%s", w, g)
		}
	}
	if strings.Contains(g, "[Profile2]") {
		t.Fatalf("gap left:\n%s", g)
	}
	// an existing gap is closed before a profile is added
	gap := "[Profile0]\nName=one\nIsRelative=1\nPath=a.one\n\n[Profile3]\nName=four\nIsRelative=1\nPath=d.four\n\n[General]\nVersion=2\n"
	os.WriteFile(filepath.Join(root, "profiles.ini"), []byte(gap), 0o644)
	if _, err := RegisterProfile(root, "new", "c.three"); err != nil {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(filepath.Join(root, "profiles.ini"))
	if g := string(got); !strings.Contains(g, "[Profile1]\nName=four") || !strings.Contains(g, "[Profile2]\nName=new") || strings.Contains(g, "[Profile3]") {
		t.Fatalf("not contiguous:\n%s", g)
	}
}

func fixtureStore(t *testing.T, root string) string {
	t.Helper()
	os.MkdirAll(filepath.Join(root, "Profile Groups"), 0o755)
	f := filepath.Join(root, "Profile Groups", "bbdb26b3.sqlite")
	db, err := sql.Open("sqlite", "file:"+f)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`CREATE TABLE Profiles (id INTEGER PRIMARY KEY, path TEXT NOT NULL UNIQUE, name TEXT NOT NULL, avatar TEXT NOT NULL, themeId TEXT NOT NULL, themeFg TEXT NOT NULL, themeBg TEXT NOT NULL)`,
		`CREATE TABLE SharedPrefs (id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, value BLOB, isBoolean INTEGER)`,
		`INSERT INTO Profiles (path,name,avatar,themeId,themeFg,themeBg) VALUES ('old.Profile 1','Original','star','dark','rgb(1,2,3)','rgb(4,5,6)')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func TestGroupStoreAddAndRemove(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "profiles.ini"), []byte("[General]\nStartWithLastProfile=1\nStoreID=bbdb26b3\n"), 0o644)
	os.Mkdir(filepath.Join(root, "old.Profile 1"), 0o700)
	os.Mkdir(filepath.Join(root, "new.Mine"), 0o700)
	f := fixtureStore(t, root)
	bak, err := AddToStore(root, "Mine", "new.Mine", "t1")
	if err != nil || bak == "" {
		t.Fatalf("add: %v %q", err, bak)
	}
	if _, err := os.Stat(bak); err != nil {
		t.Fatal("no backup of the store")
	}
	rows, err := readStore(f)
	if err != nil || len(rows) != 2 || rows[1].path != "new.Mine" || rows[1].name != "Mine" {
		t.Fatalf("rows %v %v", rows, err)
	}
	db, _ := sql.Open("sqlite", "file:"+f)
	defer db.Close()
	var av, th string
	db.QueryRow(`SELECT avatar, themeId FROM Profiles WHERE name='Mine'`).Scan(&av, &th)
	if av == "star" || av == "" || th != "dark" { // a not yet used avatar, theme copied
		t.Fatalf("avatar not renewed or theme not copied: %s %s", av, th)
	}
	// discovery sees it as a member (no stray) and a second add is a no-op
	if b, err := AddToStore(root, "Mine", "new.Mine", "t2"); err != nil || b != "" {
		t.Fatalf("second add: %v %q", err, b)
	}
	if _, err := RemoveFromStore(root, filepath.Join(root, "new.Mine"), "t3"); err != nil {
		t.Fatal(err)
	}
	rows, _ = readStore(f)
	if len(rows) != 1 || rows[0].name != "Original" {
		t.Fatalf("after remove: %v", rows)
	}
	// a root without a store is a silent no-op
	if b, err := AddToStore(t.TempDir(), "x", "y", "t"); err != nil || b != "" {
		t.Fatalf("no store: %v %q", err, b)
	}
}

func TestStrayFoldersAreReportedNotRegistered(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "profiles.ini"), []byte("[Profile0]\nName=one\nIsRelative=1\nPath=a.one\n"), 0o644)
	os.Mkdir(filepath.Join(root, "a.one"), 0o700)
	os.Mkdir(filepath.Join(root, "pxmyorot.default-release"), 0o700)
	os.WriteFile(filepath.Join(root, "pxmyorot.default-release", "prefs.js"), []byte("x"), 0o600)
	os.Mkdir(filepath.Join(root, "Crash Reports"), 0o700)
	os.Mkdir(filepath.Join(root, "plain"), 0o700)
	var strays []string
	for _, p := range readRoot(Root{Path: root, Family: Firefox}) {
		if p.Unregistered {
			strays = append(strays, filepath.Base(p.Path))
		}
	}
	if len(strays) != 1 || strays[0] != "pxmyorot.default-release" {
		t.Fatalf("strays: %v", strays)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "profiles.ini")); strings.Contains(string(b), "pxmyorot") {
		t.Fatal("discovery must not register anything")
	}
}

func TestSetStoreIDKeepsOtherPrefsAndEmptyStaysEmpty(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "profiles.ini"), []byte("[General]\nStoreID=bbdb26b3\n"), 0o644)
	fixtureStore(t, root)
	dir := filepath.Join(root, "new.Mine")
	os.Mkdir(dir, 0o700)
	if err := SetStoreID(root, dir, false); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "prefs.js"))
	if string(b) != "user_pref(\"toolkit.profiles.storeID\", \"bbdb26b3\");\n" {
		t.Fatalf("created: %q", b)
	}
	if !neverUsed(dir) {
		t.Fatal("a prefs.js with only the group id must still count as never used")
	}
	os.WriteFile(filepath.Join(dir, "prefs.js"), []byte("// Mozilla User Preferences\n"), 0o600)
	if neverUsed(dir) {
		t.Fatal("a prefs.js written by the browser (even header only) means used")
	}
	os.WriteFile(filepath.Join(dir, "prefs.js"), []byte("// c\nuser_pref(\"a.b\", 1);\nuser_pref(\"toolkit.profiles.storeID\", \"old\");\nuser_pref(\"c.d\", \"x\");"), 0o600)
	if err := SetStoreID(root, dir, false); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(filepath.Join(dir, "prefs.js"))
	want := "// c\nuser_pref(\"a.b\", 1);\nuser_pref(\"toolkit.profiles.storeID\", \"bbdb26b3\");\nuser_pref(\"c.d\", \"x\");"
	if string(b) != want {
		t.Fatalf("replaced: %q", b)
	}
	if neverUsed(dir) {
		t.Fatal("other prefs mean it was used")
	}
	// members only: a folder with no row is left alone
	other := filepath.Join(root, "other.X")
	os.Mkdir(other, 0o700)
	SetStoreID(root, other, true)
	if _, err := os.Stat(filepath.Join(other, "prefs.js")); err == nil {
		t.Fatal("non-member must not be touched")
	}
	// no store: no-op
	r2 := t.TempDir()
	if err := SetStoreID(r2, r2, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(r2, "prefs.js")); err == nil {
		t.Fatal("no store: no file")
	}
}
