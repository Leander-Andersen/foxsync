package snapshot

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"fmt"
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

// An OPFS made for another UUID cannot be read or written: it goes. The profile's own stays, and so does an unknown schema.
func TestForeignOPFSIsRemoved(t *testing.T) {
	for _, c := range []struct {
		inside  string
		version int
		stays   bool
	}{{origA, 2, false}, {origB, 2, true}, {origA, 3, true}} {
		prof := t.TempDir()
		d := filepath.Join(prof, "storage", "default", "moz-extension+++"+origB, "fs")
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		db, err := sql.Open("sqlite", filepath.Join(d, "metadata.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		h := sha256.Sum256([]byte("r\x00o\x00o\x00t\x00" + extScheme + c.inside))
		if _, err := db.Exec(fmt.Sprintf(`CREATE TABLE Entries(handle BLOB PRIMARY KEY, parent BLOB); PRAGMA user_version=%d; INSERT INTO Entries VALUES (x'%x', NULL)`, c.version, h[:])); err != nil {
			t.Fatal(err)
		}
		db.Close()
		RepairExtStorage(prof)
		if _, err := os.Stat(d); (err == nil) != c.stays {
			t.Errorf("made for %s, schema %d: stays=%v", c.inside, c.version, err == nil)
		}
	}
}

// Files that stopped syncing stay in the snapshot: for older versions an absent entry is a deletion.
func TestNoLongerSyncedEntriesAreCarried(t *testing.T) {
	e := FileEntry{Size: 1, Chunks: []string{"x"}}
	base := &Manifest{Files: map[string]FileEntry{"serviceworker.txt": e, "extension-dnr/a.json.lz4": e, "gone.txt": e},
		Extensions: map[string]*ExtRecord{"a@b": {Storage: map[string]FileEntry{"|fs/metadata.sqlite": e, "|idb/1.sqlite": e}}, "removed@b": {Storage: map[string]FileEntry{"|fs/x": e}}}}
	man := &Manifest{Files: map[string]FileEntry{}, Extensions: map[string]*ExtRecord{"a@b": {}}}
	(&Staged{}).CarryDeferred(man, base, "native")
	if len(man.Files) != 2 || len(man.Extensions) != 1 || len(man.Extensions["a@b"].Storage) != 1 {
		t.Errorf("files %v, extensions %v", man.Files, man.Extensions)
	}
}
