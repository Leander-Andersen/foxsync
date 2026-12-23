package snapshot

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

// browserDB is a database the browser keeps for itself: its layout says what the browser writes.
func browserDB(t *testing.T, profile, name string, version string) {
	t.Helper()
	p := filepath.Join(profile, "storage", "permanent", "chrome", "idb", name)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	d, err := sql.Open("sqlite", p)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Exec(`CREATE TABLE x(y); PRAGMA user_version=` + version); err != nil {
		t.Fatal(err)
	}
}

// An agent up to 0.11.0-b.7 wrote the database of a Firefox 162 into the profile of an older browser as it was: the
// add-on is dead there until the file on the disk is translated, and nothing else would change it.
func TestNewerDatabaseOnDiskIsBroughtToWhatTheBrowserOpens(t *testing.T) {
	for _, c := range []struct {
		name string
		own  []string // user_version of the browser's own databases
		want [3]int
	}{
		{"older browser", []string{"416", "416"}, [3]int{26, 0, 0}},
		{"newer browser", []string{"432"}, [3]int{27, 9, 9}},
		{"just updated", []string{"416", "432"}, [3]int{27, 9, 9}},
		{"never started", nil, [3]int{27, 9, 9}},
	} {
		t.Run(c.name, func(t *testing.T) {
			prof := t.TempDir()
			for i, v := range c.own {
				browserDB(t, prof, string(rune('a'+i))+".sqlite", v)
			}
			db := makeIDB(t, prof, 27, 9, nil)
			blob, _ := os.ReadFile(fileFor(db)("1"))
			n, warns := RepairExtStorage(prof)
			if len(warns) != 0 || n != map[bool]int{true: 1}[c.want[0] == 26] {
				t.Fatal(n, warns)
			}
			if got := formOf(t, db); got != c.want {
				t.Fatalf("%v, want %v", got, c.want)
			}
			if b, _ := os.ReadFile(fileFor(db)("1")); !bytes.Equal(b, blob) {
				t.Error("a blob was changed")
			}
			if n, _ := RepairExtStorage(prof); n != 0 {
				t.Error("not settled")
			}
			if left, _ := filepath.Glob(filepath.Join(prof, ".foxsync-tmp-*")); len(left) != 0 {
				t.Error("left behind", left)
			}
		})
	}
}

// What a crash left in the log belongs to the database and is kept.
func TestNewerDatabaseOnDiskWithALog(t *testing.T) {
	prof := t.TempDir()
	browserDB(t, prof, "a.sqlite", "416")
	db := makeIDB(t, prof, 27, 9, nil)
	d, err := sql.Open("sqlite", db)
	if err != nil {
		t.Fatal(err)
	}
	d.SetMaxOpenConns(1)
	if _, err := d.Exec(`PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; INSERT INTO file VALUES (77,1)`); err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for _, side := range []string{"", "-wal"} {
		if files[side], err = os.ReadFile(db + side); err != nil {
			t.Fatal(err)
		}
	}
	d.Close()
	_ = os.Remove(db + "-shm")
	for side, b := range files { // as a killed browser leaves it
		if err := os.WriteFile(db+side, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if n, warns := RepairExtStorage(prof); n != 1 || len(warns) != 0 {
		t.Fatal(n, warns)
	}
	d, _ = sql.Open("sqlite", db)
	defer d.Close()
	n := 0
	if err := d.QueryRow(`SELECT count(*) FROM file WHERE id=77`).Scan(&n); err != nil || n != 1 || formOf(t, db) != [3]int{26, 0, 0} {
		t.Fatal(n, err, formOf(t, db))
	}
}
