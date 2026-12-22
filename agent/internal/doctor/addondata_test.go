package doctor

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"foxsync/internal/state"
)

// A note, never a failure, only with the browser closed, and never advice that removes data.
func TestAddonDataNote(t *testing.T) {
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
	maps := []state.Mapping{{Path: prof, LogicalName: "Work", Family: "firefox"}}
	open := false
	r := &run{env: &Env{InUse: func(string) (bool, string) { return open, "" }}}
	r.checkAddonData(maps)
	if len(r.out) != 2 || r.out[0].Status != Pass || r.out[1].Status != Pass || !strings.Contains(r.out[1].Message, "Do not remove") {
		t.Fatalf("%+v", r.out)
	}
	open, r.out = true, nil
	r.checkAddonData(maps)
	if len(r.out) != 0 {
		t.Fatalf("looked at an open browser's files: %+v", r.out)
	}
}
