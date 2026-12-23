package places

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
)

// schema89 is the same database as a Firefox 162 keeps it.
func schema89(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`ALTER TABLE moz_historyvisits ADD COLUMN userContextId INTEGER NOT NULL DEFAULT 0; PRAGMA user_version=89`); err != nil {
		t.Fatal(err)
	}
}

const oneVisit = `INSERT INTO moz_places (id,url,guid,url_hash,visit_count) VALUES (1,'https://%s.example/','%sAAAAAAAAAAA',%d,1);
INSERT INTO moz_historyvisits (place_id,visit_date,visit_type) VALUES (1,%d,1);`

func TestMergeHistoryOfTwoSchemas(t *testing.T) {
	old := realPlaces(t, fmt.Sprintf(oneVisit, "old", "O", 1, 100))
	newer := realPlaces(t, fmt.Sprintf(oneVisit, "new", "N", 2, 200))
	schema89(t, newer)
	for _, c := range []struct {
		win, lose string
		version   int
	}{{old, newer, 86}, {newer, old, 89}} {
		out := filepath.Join(t.TempDir(), "o.sqlite")
		st, err := MergeHistory(c.win, c.lose, out)
		if v, _ := UserVersion(out); err != nil || st.Places != 1 || st.Visits != 1 || v != c.version {
			t.Fatal(st, err, v)
		}
	}
}

func TestSameAcrossSchemas(t *testing.T) {
	a := realPlaces(t, fmt.Sprintf(oneVisit, "x", "X", 1, 100))
	b := realPlaces(t, fmt.Sprintf(oneVisit, "x", "X", 1, 100))
	if SameAcrossSchemas(a, b) {
		t.Fatal("equal schemas are compared by their bytes")
	}
	schema89(t, b)
	if !SameAcrossSchemas(a, b) || !SameAcrossSchemas(b, a) {
		t.Fatal("the same rows")
	}
	db, _ := sql.Open("sqlite", "file:"+b)
	defer db.Close()
	if _, err := db.Exec(`UPDATE moz_historyvisits SET userContextId=3`); err != nil {
		t.Fatal(err)
	}
	if SameAcrossSchemas(a, b) {
		t.Fatal("a visit in a container is something the older one does not hold")
	}
}
