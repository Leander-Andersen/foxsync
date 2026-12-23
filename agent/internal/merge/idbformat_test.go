package merge

import (
	"database/sql"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/klauspost/compress/snappy"

	"foxsync/internal/snapshot"
)

// The same rows in the newer and in the older IndexedDB format are the same database (DESIGN section 77).
func TestSameDatabaseInEitherFormat(t *testing.T) {
	t.Parallel()
	s := newStore()
	entry := func(layout int, version byte) snapshot.FileEntry {
		p := filepath.Join(t.TempDir(), "db")
		db, err := sql.Open("sqlite", p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`CREATE TABLE object_data(object_store_id INTEGER, key TEXT, file_ids TEXT, data BLOB); PRAGMA user_version=` + strconv.Itoa(layout<<4)); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO object_data VALUES (1,'k',NULL,?)`, snappy.Encode(nil, []byte{3, 0, version, 0, 0, 0, 0xf1, 0xff, 'v'})); err != nil {
			t.Fatal(err)
		}
		db.Close()
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		id := s.ID(b)
		s.m[id] = b
		return snapshot.FileEntry{Chunks: []string{id}, Size: int64(len(b))}
	}
	m := &merger{o: opts(s)}
	if !m.sameDB(entry(27, 9), entry(26, 0)) {
		t.Fatal("the two formats of one database count as different")
	}
}
