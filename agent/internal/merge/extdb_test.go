package merge

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"foxsync/internal/snapshot"
)

const pwRows = "support@lastpass.com"

func extDB(t *testing.T, rows map[string]string) []byte {
	t.Helper()
	p := filepath.Join(t.TempDir(), "db")
	db, err := sql.Open("sqlite", p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE storage_sync_data (ext_id TEXT NOT NULL PRIMARY KEY, data TEXT, sync_change_counter INTEGER NOT NULL DEFAULT 1)`); err != nil {
		t.Fatal(err)
	}
	for id, v := range rows {
		if _, err := db.Exec(`INSERT INTO storage_sync_data (ext_id, data) VALUES (?, ?)`, id, v); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Versions of the shared database that differ only in a password manager's rows are the same: no conflict, and the
// result carries no such row. A real change next to it still wins without one.
func TestSharedDatabaseDiffersOnlyInPasswordManagerRows(t *testing.T) {
	const f = "storage-sync-v2.sqlite"
	s := newStore()
	man := func(mtime int64, rows map[string]string) *snapshot.Manifest {
		return &snapshot.Manifest{V: 2, Files: map[string]snapshot.FileEntry{f: s.file(string(extDB(t, rows)), mtime)}}
	}
	check := func(name string, b, l, r *snapshot.Manifest, want string) {
		t.Helper()
		res, err := Merge(b, l, r, Options{Store: s, Now: 100, TmpDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.New) != 0 {
			t.Errorf("%s: conflicts %+v", name, res.New)
		}
		var content []byte
		for _, id := range res.Manifest.Files[f].Chunks {
			c, ok := res.NewBlobs[id]
			if !ok {
				c, err = s.Get(id)
				if err != nil {
					t.Fatal(err)
				}
			}
			content = append(content, c...)
		}
		if strings.Contains(string(content), "SECRET") || !strings.Contains(string(content), want) {
			t.Errorf("%s: wrong content (secret=%v, want %q)", name, strings.Contains(string(content), "SECRET"), want)
		}
	}
	base := man(10, map[string]string{"a@example.org": "value-1", pwRows: "SECRET-0"})
	check("only the rows differ", base, man(20, map[string]string{"a@example.org": "value-1"}), man(30, map[string]string{"a@example.org": "value-1", pwRows: "SECRET-1"}), "value-1")
	check("local change, remote rows", base, man(20, map[string]string{"a@example.org": "value-2"}), man(30, map[string]string{"a@example.org": "value-1", pwRows: "SECRET-1"}), "value-2")
}
