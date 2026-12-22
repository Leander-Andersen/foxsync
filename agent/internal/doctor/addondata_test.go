package doctor

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"foxsync/internal/state"
)

func TestAddonDataCheck(t *testing.T) {
	prof := t.TempDir()
	dir := filepath.Join(prof, "storage", "default", "moz-extension+++aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa", "idb")
	if err := os.MkdirAll(filepath.Join(dir, "1.files"), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "1.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`PRAGMA user_version=416; CREATE TABLE file(id INTEGER PRIMARY KEY, refcount INTEGER); INSERT INTO file VALUES (1, 1)`)
	db.Close()
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, "1.files", "2"), []byte("x"), 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	r := &run{}
	r.checkAddonData([]state.Mapping{{Path: prof, LogicalName: "Work", Family: "firefox"}})
	if len(r.out) != 2 || r.out[0].Status != Fail || !strings.Contains(r.out[0].Fix, "foxsync sync") || !strings.Contains(r.out[1].Message, "not there") {
		t.Fatalf("%+v", r.out)
	}
}
