package chromium

import (
	"database/sql"
	"path/filepath"
	"testing"
)

const histSchema = `
CREATE TABLE meta(key LONGVARCHAR NOT NULL UNIQUE PRIMARY KEY, value LONGVARCHAR);
INSERT INTO meta VALUES ('version','70'),('last_compatible_version','16');
CREATE TABLE urls(id INTEGER PRIMARY KEY AUTOINCREMENT,url LONGVARCHAR,title LONGVARCHAR,visit_count INTEGER DEFAULT 0 NOT NULL,typed_count INTEGER DEFAULT 0 NOT NULL,last_visit_time INTEGER NOT NULL,hidden INTEGER DEFAULT 0 NOT NULL);
CREATE TABLE visits(id INTEGER PRIMARY KEY AUTOINCREMENT,url INTEGER NOT NULL,visit_time INTEGER NOT NULL,from_visit INTEGER,external_referrer_url TEXT,transition INTEGER DEFAULT 0 NOT NULL,segment_id INTEGER,visit_duration INTEGER DEFAULT 0 NOT NULL,incremented_omnibox_typed_score BOOLEAN DEFAULT FALSE NOT NULL,opener_visit INTEGER,originator_cache_guid TEXT,originator_visit_id INTEGER,originator_from_visit INTEGER,originator_opener_visit INTEGER,is_known_to_sync BOOLEAN DEFAULT FALSE NOT NULL,consider_for_ntp_most_visited BOOLEAN DEFAULT FALSE NOT NULL,visited_link_id INTEGER DEFAULT 0 NOT NULL,app_id TEXT);
`

func mkHist(t *testing.T, dir, name, version string, stmts ...string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	db, err := sql.Open("sqlite", dsn(p, false))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(histSchema); err != nil {
		t.Fatal(err)
	}
	if version != "70" {
		if _, err := db.Exec(`UPDATE meta SET value=? WHERE key='version'`, version); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	return p
}

func count(t *testing.T, p, q string) int {
	t.Helper()
	db, err := sql.Open("sqlite", dsn(p, true))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(q).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestMergeHistoryUnion(t *testing.T) {
	dir := t.TempDir()
	w := mkHist(t, dir, "w", "70",
		`INSERT INTO urls (id,url,title,visit_count,typed_count,last_visit_time) VALUES (1,'https://example.org/a','A',2,1,300),(2,'https://example.org/only-w','',1,0,100)`,
		`INSERT INTO visits (id,url,visit_time) VALUES (1,1,200),(2,1,300),(3,2,100)`)
	l := mkHist(t, dir, "l", "70",
		`INSERT INTO urls (id,url,title,visit_count,typed_count,last_visit_time) VALUES (1,'https://example.org/a','A2',2,3,400),(2,'https://example.org/only-l','L',1,0,250),(3,'https://example.org/only-w','From L',1,0,90)`,
		`INSERT INTO visits (id,url,visit_time,from_visit) VALUES (1,1,200,NULL),(2,1,400,1),(3,2,250,NULL),(4,3,90,NULL)`)
	out := filepath.Join(dir, "out")
	st, err := MergeHistory(w, l, out)
	if err != nil {
		t.Fatal(err)
	}
	if st.URLs != 1 || st.Visits != 3 {
		t.Fatalf("stats %+v", st)
	}
	if n := count(t, out, `SELECT COUNT(*) FROM urls`); n != 3 {
		t.Fatalf("%d pages", n)
	}
	if n := count(t, out, `SELECT COUNT(*) FROM visits`); n != 6 { // w: 3, l adds (a,400) (only-l,250) (only-w,90)
		t.Fatalf("%d visits", n)
	}
	// the shared visit (a, 200) is not doubled
	if n := count(t, out, `SELECT COUNT(*) FROM visits v JOIN urls u ON u.id=v.url WHERE u.url='https://example.org/a' AND v.visit_time=200`); n != 1 {
		t.Fatalf("visit counted %d times", n)
	}
	if n := count(t, out, `SELECT visit_count FROM urls WHERE url='https://example.org/a'`); n != 3 {
		t.Fatalf("visit_count %d", n)
	}
	if n := count(t, out, `SELECT typed_count FROM urls WHERE url='https://example.org/a'`); n != 3 {
		t.Fatalf("typed_count %d", n)
	}
	if n := count(t, out, `SELECT last_visit_time FROM urls WHERE url='https://example.org/a'`); n != 400 {
		t.Fatalf("last_visit_time %d", n)
	}
	// the title the winner had stays; an empty one is filled from the loser
	if n := count(t, out, `SELECT COUNT(*) FROM urls WHERE url='https://example.org/a' AND title='A'`); n != 1 {
		t.Fatal("winner's title replaced")
	}
	if n := count(t, out, `SELECT COUNT(*) FROM urls WHERE url='https://example.org/only-w' AND title='From L'`); n != 1 {
		t.Fatal("empty title not filled")
	}
	// the referrer of the new visit points at the winner's copy of the shared visit
	if n := count(t, out, `SELECT COUNT(*) FROM visits v WHERE v.visit_time=400 AND v.from_visit = (SELECT id FROM visits WHERE visit_time=200)`); n != 1 {
		t.Fatal("from_visit not mapped")
	}
	// inputs untouched
	if n := count(t, w, `SELECT COUNT(*) FROM visits`); n != 3 {
		t.Fatal("winner file changed")
	}
	// commutative in content: swapping winner and loser gives the same set of visits
	out2 := filepath.Join(dir, "out2")
	if _, err := MergeHistory(l, w, out2); err != nil {
		t.Fatal(err)
	}
	if n := count(t, out2, `SELECT COUNT(*) FROM visits`); n != 6 {
		t.Fatalf("swapped: %d visits", n)
	}
}

func TestMergeHistoryRefusesUnknownOrDifferent(t *testing.T) {
	dir := t.TempDir()
	a := mkHist(t, dir, "a", "70")
	b := mkHist(t, dir, "b", "999")
	c := mkHist(t, dir, "c", "999")
	if _, err := MergeHistory(a, b, filepath.Join(dir, "o1")); err == nil {
		t.Fatal("different versions merged")
	}
	if _, err := MergeHistory(b, c, filepath.Join(dir, "o2")); err == nil {
		t.Fatal("unknown version merged")
	}
	if v, comp, err := HistoryVersion(a); err != nil || v != 70 || comp != 16 {
		t.Fatalf("version %d %d %v", v, comp, err)
	}
}
