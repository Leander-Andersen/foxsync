package snapshot

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"foxsync/internal/places"
)

const (
	origA = "aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa"
	origB = "bbbbbbbb-2222-4222-8222-bbbbbbbbbbbb"
	origC = "^userContextId=4294967295"
)

// extFolder writes a storage folder for uuid dir whose files name uuid inside.
func extFolder(t *testing.T, prof, dir, inside string) string {
	t.Helper()
	d := filepath.Join(prof, "storage", "default", "moz-extension+++"+dir+origC)
	if err := os.MkdirAll(filepath.Join(d, "idb"), 0o700); err != nil {
		t.Fatal(err)
	}
	meta := "\x00\x01time\x00" + inside + origC + "\x00\x00M" + extScheme + inside + origC + "\x00"
	if err := os.WriteFile(filepath.Join(d, ".metadata-v2"), []byte(meta), 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(d, "idb", "1.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE database(name TEXT PRIMARY KEY, origin TEXT NOT NULL) WITHOUT ROWID; CREATE TABLE object_data(k, v);
		INSERT INTO object_data VALUES (1, 'saved'); INSERT INTO database VALUES ('s', '` + extScheme + inside + origC + `')`); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestRepairExtStorage(t *testing.T) {
	prof := t.TempDir()
	d := extFolder(t, prof, origB, origA)
	good := extFolder(t, prof, origA, origA)
	goodMeta, _ := os.ReadFile(filepath.Join(good, ".metadata-v2"))
	n, warns := RepairExtStorage(prof)
	if n != 1 || len(warns) != 0 {
		t.Fatalf("repaired %d, %v", n, warns)
	}
	db := filepath.Join(d, "idb", "1.sqlite")
	if o := places.Origin(db); o != extScheme+origB+origC {
		t.Errorf("database: %s", o)
	}
	b, _ := os.ReadFile(filepath.Join(d, ".metadata-v2"))
	if bytes.Contains(b, []byte(origA)) || bytes.Count(b, []byte(origB)) != 2 {
		t.Errorf("metadata: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(good, ".metadata-v2")); !bytes.Equal(b, goodMeta) {
		t.Error("a right folder was changed")
	}
	if n, _ := RepairExtStorage(prof); n != 0 {
		t.Errorf("not settled: %d", n)
	}
}

// The same data is the same bytes in a snapshot, whatever UUID the add-on has in the profile.
func TestStagedDatabaseIsNeutral(t *testing.T) {
	var got [][]byte
	for _, u := range []string{origA, origB} {
		dst := filepath.Join(t.TempDir(), "x")
		if err := places.Backup(filepath.Join(extFolder(t, t.TempDir(), u, u), "idb", "1.sqlite"), dst); err != nil {
			t.Fatal(err)
		}
		if err := NeutraliseOrigin(dst); err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(dst)
		got = append(got, b)
	}
	if !bytes.Equal(got[0], got[1]) || !bytes.Contains(got[0], []byte(NeutralUUID)) {
		t.Error("differs per computer")
	}
}
