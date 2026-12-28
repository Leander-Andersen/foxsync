package chromium

import (
	"database/sql"
	"testing"
)

func mkDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", dsn(path, false))
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func TestImportHistory(t *testing.T) {
	dir := t.TempDir()
	const end, start = "805306368", "268435456" // 0x30000000 = a whole navigation, 0x10000000 = only its first step
	dst := mkHist(t, dir, "dst", "70",
		`INSERT INTO urls (id,url,title,visit_count,typed_count,last_visit_time) VALUES (1,'https://example.org/a','A',1,0,1000)`,
		`INSERT INTO visits (id,url,visit_time,transition) VALUES (1,1,1000,`+end+`)`)
	src := mkHist(t, dir, "src", "70",
		`INSERT INTO urls (id,url,title,visit_count,typed_count,last_visit_time,hidden) VALUES
			(1,'https://example.org/a','other',9,9,2000,0),(2,'https://example.org/b','B',1,0,3000,0),(3,'chrome://settings/','S',1,0,3100,0),(4,'https://example.org/frame','F',1,0,3200,1)`,
		`INSERT INTO visits (url,visit_time,transition) VALUES (1,1000,`+end+`),(1,2000,`+end+`+1),(2,3000,`+end+`),(2,3001,`+start+`),(2,3002,`+end+`+8),
			(3,3100,`+end+`),(4,3200,`+end+`+3),(2,10,`+end+`)`)
	seen := map[uint64]bool{}
	run := func() (HistoryStats, []VisitKey) {
		t.Helper()
		keys, err := VisitKeys(dst)
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range keys {
			seen[k.Hash] = true
		}
		st, added, err := ImportHistory(dst, src, seen, 100)
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range added {
			seen[k.Hash] = true
		}
		return st, added
	}
	// the visit at 1000 is here already, the step, the reload, the frame, the browser's own page and the old one stay out
	if st, _ := run(); st.URLs != 1 || st.Visits != 2 {
		t.Fatalf("first: %+v", st)
	}
	check := func(q string, want int) {
		t.Helper()
		if got := count(t, dst, q); got != want {
			t.Errorf("%s = %d, want %d", q, got, want)
		}
	}
	check(`SELECT visit_count FROM urls WHERE url='https://example.org/a'`, 2)
	check(`SELECT typed_count FROM urls WHERE url='https://example.org/a'`, 1)
	check(`SELECT last_visit_time FROM urls WHERE url='https://example.org/a'`, 2000)
	check(`SELECT visit_count FROM urls WHERE url='https://example.org/b'`, 1)
	check(`SELECT COUNT(*) FROM urls WHERE title='A'`, 1)
	if st, _ := run(); st.Visits != 0 {
		t.Fatalf("again: %+v", st)
	}
	check(`SELECT COUNT(*) FROM visits`, 3)
	// deleted here: it stays deleted, although the other browser still has it
	db := mkDB(t, dst)
	for _, q := range []string{`DELETE FROM visits WHERE url=(SELECT id FROM urls WHERE url='https://example.org/b')`, `DELETE FROM urls WHERE url='https://example.org/b'`} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	if st, _ := run(); st.Visits != 0 || st.URLs != 0 {
		t.Fatalf("deleted came back: %+v", st)
	}
	old := mkHist(t, dir, "v71", "71")
	if _, _, err := ImportHistory(dst, old, seen, 0); err == nil {
		t.Fatal("an unknown version was taken")
	}
}
