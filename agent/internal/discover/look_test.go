package discover

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestReadWriteLook(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "Profile Groups"), 0o700)
	os.MkdirAll(filepath.Join(root, "a.one"), 0o700)
	os.MkdirAll(filepath.Join(root, "b.two"), 0o700)
	os.WriteFile(filepath.Join(root, "a.one", "prefs.js"), []byte(`user_pref("toolkit.profiles.storeID", "s1");`+"\n"), 0o600)
	os.WriteFile(filepath.Join(root, "profiles.ini"), []byte("[Profile0]\nName=one\nIsRelative=1\nPath=a.one\nStoreID=s1\n"), 0o644)
	db, err := sql.Open("sqlite", filepath.Join(root, "Profile Groups", "s1.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	db.Exec(`CREATE TABLE Profiles (id INTEGER PRIMARY KEY, path TEXT, name TEXT, avatar TEXT, themeId TEXT, themeFg TEXT, themeBg TEXT)`)
	db.Exec(`INSERT INTO Profiles (path,name,avatar,themeId,themeFg,themeBg) VALUES ('a.one','one','book','default-theme@mozilla.org','rgb(0,0,0)','rgb(9,9,9)'),('b.two','two','star','x','y','z')`)
	db.Close()

	r, ok := ReadLook(root, filepath.Join(root, "a.one"))
	if !ok || r.Avatar != "book" || r.ThemeBg != "rgb(9,9,9)" {
		t.Fatalf("read %+v %v", r, ok)
	}
	ch, err := WriteLook(root, filepath.Join(root, "a.one"), LookRow{Avatar: "c1d2", AvatarData: []byte("\x89PNG\r\n\x1a\nimg"), ThemeID: "firefox-compact-dark@mozilla.org", ThemeFg: "rgb(1,1,1)", ThemeBg: "rgb(2,2,2)"}, "t1")
	if err != nil || !ch {
		t.Fatal(ch, err)
	}
	r, _ = ReadLook(root, filepath.Join(root, "a.one"))
	if r.Avatar != "c1d2" || r.ThemeID != "firefox-compact-dark@mozilla.org" || string(r.AvatarData) != "\x89PNG\r\n\x1a\nimg" {
		t.Fatalf("after write %+v", r)
	}
	other, _ := ReadLook(root, filepath.Join(root, "b.two"))
	if other == nil || other.Avatar != "star" {
		t.Fatal("other row changed")
	}
	if _, err := os.Stat(filepath.Join(root, "Profile Groups", "s1.sqlite.foxsync-bak-t1")); err != nil {
		t.Fatal("no backup")
	}
	if ch, _ := WriteLook(root, filepath.Join(root, "a.one"), LookRow{Avatar: "c1d2", AvatarData: []byte("\x89PNG\r\n\x1a\nimg"), ThemeID: "firefox-compact-dark@mozilla.org", ThemeFg: "rgb(1,1,1)", ThemeBg: "rgb(2,2,2)"}, "t2"); ch {
		t.Fatal("unchanged write")
	}
	if _, err := WriteLook(root, filepath.Join(root, "c.none"), LookRow{Avatar: "book"}, "t3"); err != ErrNotMember {
		t.Fatal("non-member", err)
	}
	if _, err := WriteLook(root, filepath.Join(root, "a.one"), LookRow{Avatar: "../evil", AvatarData: []byte("x")}, "t4"); err == nil {
		t.Fatal("path escape accepted")
	}
}
