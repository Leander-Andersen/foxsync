package discover

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

// A store the browser holds open in WAL mode keeps recent rows in the -wal. The backup must be one consistent file that
// holds them (VACUUM INTO), not a main file plus a -wal copied at another moment.
func TestBackupStoreIsOneConsistentFile(t *testing.T) {
	root := t.TempDir()
	f := fixtureStore(t, root)
	db, err := sql.Open("sqlite", "file:"+f+"?_pragma=journal_mode(wal)&_pragma=wal_autocheckpoint(0)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`INSERT INTO Profiles (path,name,avatar,themeId,themeFg,themeBg) VALUES ('shop.Profile 2','Shop','star','dark','a','b')`); err != nil {
		t.Fatal(err)
	}
	bak, err := backupStore(f, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(bak + "-wal"); err == nil {
		t.Fatal("the backup came with a -wal: it is not one self-contained file")
	}
	lone := filepath.Join(t.TempDir(), "lone.sqlite")
	b, _ := os.ReadFile(bak)
	if err := os.WriteFile(lone, b, 0o600); err != nil {
		t.Fatal(err)
	}
	rows, err := readStore(lone)
	if err != nil || len(rows) != 2 || rows[1].name != "Shop" {
		t.Fatalf("the backup file alone lacks the row held in the -wal: %v %v", rows, err)
	}
}
