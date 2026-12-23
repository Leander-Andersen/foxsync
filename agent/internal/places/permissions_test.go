package places

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

// The rows of this computer cannot be kept from a file that cannot be read: that is said, not swallowed.
func TestKeepOwnPermsSaysWhenItCannot(t *testing.T) {
	dir := t.TempDir()
	cur, next := filepath.Join(dir, "cur"), filepath.Join(dir, "next")
	db, err := sql.Open("sqlite", next)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`CREATE TABLE moz_perms (id INTEGER PRIMARY KEY,origin TEXT,type TEXT,permission INTEGER,expireType INTEGER,expireTime INTEGER,modificationTime INTEGER)`, `PRAGMA user_version=13`} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	if err := KeepOwnPerms(cur, next); err != nil {
		t.Fatal("no file yet is not an error:", err)
	}
	if err := os.WriteFile(cur, []byte("not a database"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := KeepOwnPerms(cur, next); err == nil {
		t.Fatal("no error")
	}
}
