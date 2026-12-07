package discover

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"foxsync/internal/ini"
)

// laptopRoot is the exact state of a real Waterfox 6.7.9 root after foxsync 0.10.0 removed the two old profiles: no
// [ProfileN] section left, the install default names a deleted folder, four members only in the store.
func laptopRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	dirs := []string{"2bj0qdtg.Work", "x3d2tw62.Shop", "0xc889vz.Admin-desk", "yx1yqycy.User"}
	for _, d := range dirs {
		os.Mkdir(filepath.Join(root, d), 0o700)
		os.WriteFile(filepath.Join(root, d, "prefs.js"), []byte("user_pref(\"browser.profiles.created\", true);\nuser_pref(\"toolkit.profiles.storeID\", \"8b5bd8b8\");\n"), 0o600)
	}
	os.WriteFile(filepath.Join(root, "profiles.ini"), []byte("[Install2AEECB27E640F2AD]\nDefault=gjlmmkq0.default-release\nLocked=1\n\n[General]\nStartWithLastProfile=1\nVersion=2\n"), 0o644)
	os.WriteFile(filepath.Join(root, "installs.ini"), []byte("[2AEECB27E640F2AD]\nDefault=gjlmmkq0.default-release\nLocked=1\n"), 0o644)
	os.MkdirAll(filepath.Join(root, "Profile Groups"), 0o755)
	db, err := sql.Open("sqlite", "file:"+filepath.Join(root, "Profile Groups", "8b5bd8b8.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`CREATE TABLE Profiles (id INTEGER PRIMARY KEY, path TEXT NOT NULL UNIQUE, name TEXT NOT NULL, avatar TEXT NOT NULL, themeId TEXT NOT NULL, themeFg TEXT NOT NULL, themeBg TEXT NOT NULL)`,
		`INSERT INTO Profiles (path,name,avatar,themeId,themeFg,themeBg) VALUES ('2bj0qdtg.Work','Work','book','default','',''),('x3d2tw62.Shop','Shop','briefcase','default','',''),('0xc889vz.Admin-desk','Admin desk','flower','default','',''),('yx1yqycy.User','User','heart','default','','')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func sectionsWith(t *testing.T, file, key, val string) []ini.Section {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var out []ini.Section
	for _, s := range ini.Parse(b) {
		if s.Keys[key] == val {
			out = append(out, s)
		}
	}
	return out
}

func TestAnchorRepairsLaptopState(t *testing.T) {
	root := laptopRoot(t)
	ch, err := ensureAnchor(root, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(ch) != 3 { // pointer added, profiles.ini install default, installs.ini default
		t.Fatalf("changes = %+v", ch)
	}
	anc := sectionsWith(t, filepath.Join(root, "profiles.ini"), "StoreID", "8b5bd8b8")
	if len(anc) != 1 || anc[0].Name != "Profile0" || anc[0].Keys["Path"] != "2bj0qdtg.Work" || anc[0].Keys["ShowSelector"] != "1" || anc[0].Keys["IsRelative"] != "1" || anc[0].Keys["Name"] != "Work" {
		t.Fatalf("pointer section = %+v", anc)
	}
	if s := sectionsWith(t, filepath.Join(root, "profiles.ini"), "Default", "2bj0qdtg.Work"); len(s) != 1 || s[0].Name != "Install2AEECB27E640F2AD" || s[0].Keys["Locked"] != "1" {
		t.Fatalf("install default = %+v", s)
	}
	if s := sectionsWith(t, filepath.Join(root, "installs.ini"), "Default", "2bj0qdtg.Work"); len(s) != 1 {
		t.Fatalf("installs.ini default = %+v", s)
	}
	for _, f := range []string{"profiles.ini", "installs.ini"} {
		if _, err := os.Stat(filepath.Join(root, f+".foxsync-bak-s1")); err != nil {
			t.Fatalf("no backup of %s: %v", f, err)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(root, "profiles.ini")); testing.Verbose() {
		t.Logf("\n%s", b)
	}
	// every member is still listed, once
	ps := readRoot(Root{Path: root})
	names := map[string]int{}
	for _, p := range ps {
		names[p.Name]++
	}
	for _, n := range []string{"Work", "Shop", "Admin desk", "User"} {
		if names[n] != 1 {
			t.Fatalf("profile %q listed %d times: %+v", n, names[n], ps)
		}
	}
	// idempotent: a second pass changes nothing
	before, _ := os.ReadFile(filepath.Join(root, "profiles.ini"))
	ch, err = ensureAnchor(root, "s2")
	if err != nil || len(ch) != 0 {
		t.Fatalf("second pass: %+v %v", ch, err)
	}
	after, _ := os.ReadFile(filepath.Join(root, "profiles.ini"))
	if string(before) != string(after) {
		t.Fatal("second pass rewrote profiles.ini")
	}
}

func TestAnchorLeavesHealthyRootAlone(t *testing.T) {
	root, _ := ownerRoot(t)
	before, _ := os.ReadFile(filepath.Join(root, "profiles.ini"))
	ch, err := ensureAnchor(root, "s1")
	if err != nil || len(ch) != 0 {
		t.Fatalf("healthy root changed: %+v %v", ch, err)
	}
	after, _ := os.ReadFile(filepath.Join(root, "profiles.ini"))
	if string(before) != string(after) {
		t.Fatal("healthy root rewritten")
	}
}

// Deleting the group's launcher (the section that carries StoreID) must hand the pointer to a member that is left,
// and repoint the install default.
func TestDeletingLauncherKeepsPointer(t *testing.T) {
	root, _ := ownerRoot(t)
	launcher := filepath.Join(root, "u3uffnqd.default-release-1792869156048")
	if err := os.Rename(launcher, filepath.Join(t.TempDir(), "trashed")); err != nil { // what profile delete does first
		t.Fatal(err)
	}
	if _, err := unregisterProfile(root, launcher, "s1"); err != nil {
		t.Fatal(err)
	}
	anc := sectionsWith(t, filepath.Join(root, "profiles.ini"), "StoreID", "bbdb26b3")
	if len(anc) != 1 || anc[0].Keys["Path"] != "wVodvJfn.Profile 1" || anc[0].Keys["ShowSelector"] != "1" {
		t.Fatalf("pointer after deleting the launcher = %+v", anc)
	}
	if s := sectionsWith(t, filepath.Join(root, "profiles.ini"), "Default", "wVodvJfn.Profile 1"); len(s) != 1 || !strings.HasPrefix(s[0].Name, "Install") {
		t.Fatalf("install default = %+v", s)
	}
	// the classic profiles are untouched
	b, _ := os.ReadFile(filepath.Join(root, "profiles.ini"))
	for _, want := range []string{"Path=5ebs9x6k.User", "Path=5dv0jcks.Admin-desk", "Path=q88fw1p6.default"} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("lost %s:\n%s", want, b)
		}
	}
}

// A pointer whose folder is gone is moved to a member that exists instead of adding a second one.
func TestAnchorMovesStalePointer(t *testing.T) {
	root := laptopRoot(t)
	ini := "[General]\nStartWithLastProfile=1\nVersion=2\n\n[Profile0]\nName=default-release\nIsRelative=1\nPath=gjlmmkq0.default-release\nStoreID=8b5bd8b8\nShowSelector=1\n\n[Install2AEECB27E640F2AD]\nDefault=gjlmmkq0.default-release\nLocked=1\n"
	os.WriteFile(filepath.Join(root, "profiles.ini"), []byte(ini), 0o644)
	if _, err := ensureAnchor(root, "s1"); err != nil {
		t.Fatal(err)
	}
	anc := sectionsWith(t, filepath.Join(root, "profiles.ini"), "StoreID", "8b5bd8b8")
	if len(anc) != 1 || anc[0].Keys["Path"] != "2bj0qdtg.Work" || anc[0].Keys["Name"] != "Work" {
		t.Fatalf("stale pointer not moved: %+v", anc)
	}
}

// A root without a store and with healthy entries is never touched; one whose install default is gone gets the
// first existing profile.
func TestAnchorClassicRoot(t *testing.T) {
	root := t.TempDir()
	os.Mkdir(filepath.Join(root, "abc.default"), 0o700)
	ini := "[Install1]\nDefault=gone.default\nLocked=1\n\n[Profile0]\nName=default\nIsRelative=1\nPath=abc.default\n\n[General]\nStartWithLastProfile=1\n"
	os.WriteFile(filepath.Join(root, "profiles.ini"), []byte(ini), 0o644)
	ch, err := ensureAnchor(root, "s1")
	if err != nil || len(ch) != 1 {
		t.Fatalf("%+v %v", ch, err)
	}
	if s := sectionsWith(t, filepath.Join(root, "profiles.ini"), "Default", "abc.default"); len(s) != 1 {
		t.Fatal("install default not repointed")
	}
	if _, err := os.Stat(filepath.Join(root, "Profile Groups")); err == nil {
		t.Fatal("created a store")
	}
}

// A wiped browser folder (the laptop on 2026-12-07): every old profile folder deleted by hand, the store still lists
// them, profiles.ini has no pointer and its install default names a deleted folder. Adding a synced profile must make
// it visible in the picker at once: pointer to the new member, install defaults on it, without waiting for the
// daemon. Adding more profiles afterwards keeps that one pointer.
func TestRegisterNewAnchorsWipedRoot(t *testing.T) {
	root := laptopRoot(t)
	for _, d := range []string{"2bj0qdtg.Work", "x3d2tw62.Shop", "0xc889vz.Admin-desk", "yx1yqycy.User"} {
		if err := os.RemoveAll(filepath.Join(root, d)); err != nil {
			t.Fatal(err)
		}
	}
	// nothing to point at yet: the repair leaves the files alone
	if ch, err := EnsureAnchor(root, "s0"); err != nil || len(ch) != 0 {
		t.Fatalf("repair without members: %+v %v", ch, err)
	}
	for i, n := range []string{"User", "Work"} {
		rel := []string{"rcqm1fll.User", "doockbuz.Work"}[i]
		if err := os.Mkdir(filepath.Join(root, rel), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := RegisterNew(root, n, rel, "s"+rel); err != nil {
			t.Fatalf("register %s: %v", n, err)
		}
		anc := sectionsWith(t, filepath.Join(root, "profiles.ini"), "StoreID", "8b5bd8b8")
		if len(anc) != 1 || anc[0].Keys["Path"] != "rcqm1fll.User" || anc[0].Keys["ShowSelector"] != "1" {
			b, _ := os.ReadFile(filepath.Join(root, "profiles.ini"))
			t.Fatalf("after adding %s: pointer = %+v\n%s", n, anc, b)
		}
		if s := sectionsWith(t, filepath.Join(root, "profiles.ini"), "Default", "rcqm1fll.User"); len(s) != 1 || !strings.HasPrefix(s[0].Name, "Install") {
			t.Fatalf("install default in profiles.ini = %+v", s)
		}
		if s := sectionsWith(t, filepath.Join(root, "installs.ini"), "Default", "rcqm1fll.User"); len(s) != 1 {
			t.Fatalf("installs.ini default = %+v", s)
		}
		if id := prefStoreID(filepath.Join(root, rel)); id != "8b5bd8b8" {
			t.Fatalf("storeID pref of %s = %q", rel, id)
		}
	}
	// the browser sees both new profiles, once each
	names := map[string]int{}
	for _, p := range readRoot(Root{Path: root}) {
		if p.Exists {
			names[p.Name]++
		}
	}
	if names["User"] != 1 || names["Work"] != 1 {
		t.Fatalf("listed: %+v", names)
	}
}

// A browser folder that was removed completely (and never started again): the first added profile gets a classic
// profiles.ini entry that is the install default, so the browser starts it.
func TestRegisterNewIntoMissingRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "firefox")
	if err := os.MkdirAll(filepath.Join(root, "abcd1234.User"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := RegisterNew(root, "User", "abcd1234.User", "s1"); err != nil {
		t.Fatal(err)
	}
	ps := readRoot(Root{Path: root})
	if len(ps) != 1 || ps[0].Name != "User" || !ps[0].Exists {
		b, _ := os.ReadFile(filepath.Join(root, "profiles.ini"))
		t.Fatalf("profiles = %+v\n%s", ps, b)
	}
}
