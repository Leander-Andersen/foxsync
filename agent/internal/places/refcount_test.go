package places

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func counts(t *testing.T, path string) map[string]int {
	t.Helper()
	db, err := sql.Open("sqlite", dsn(path, true))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT url, foreign_count FROM moz_places`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var u string
		var n int
		if err := rows.Scan(&u, &n); err != nil {
			t.Fatal(err)
		}
		out[u] = n
	}
	return out
}

const twoPages = `INSERT INTO moz_places (id,url,guid,foreign_count) VALUES (1,'https://a.example/','AAAAAAAAAAAA',1),(2,'https://b.example/','BBBBBBBBBBBB',1);
INSERT INTO moz_bookmarks (id,type,fk,parent,position,guid,dateAdded,lastModified) VALUES (10,1,1,3,0,'bmA000000001',1,1),(11,1,2,3,1,'bmB000000001',1,1);`

// Firefox deletes a page that nothing points at, and with it the bookmark: every write must leave the counts right.
func TestApplyCountsTheBookmarksOfAPage(t *testing.T) {
	p := fixture(t, 86, twoPages)
	tr, err := Extract(p)
	if err != nil {
		t.Fatal(err)
	}
	n := tr.Nodes["bmA000000001"] // moved to a new page
	n.URL = "https://new.example/"
	tr.Nodes["bmA000000001"] = n
	tr.Nodes["bmN000000001"] = Node{Parent: "unfiled_____", Type: TypeBookmark, URL: "https://new.example/", Added: 1, Modified: 1}
	delete(tr.Nodes, "bmB000000001")
	if _, err := Apply(p, tr); err != nil {
		t.Fatal(err)
	}
	got := counts(t, p)
	if got["https://new.example/"] != 2 || got["https://a.example/"] != 0 || got["https://b.example/"] != 0 {
		t.Fatalf("%v", got)
	}
}

func TestRepairCounts(t *testing.T) {
	p := fixture(t, 86, twoPages+`CREATE TABLE moz_keywords (id INTEGER PRIMARY KEY, keyword TEXT UNIQUE, place_id INTEGER, post_data TEXT);
INSERT INTO moz_keywords (keyword,place_id) VALUES ('b',2);`)
	if n, err := RepairCounts(p); err != nil || n != 1 { // page 2: a bookmark and a keyword, counted 1
		t.Fatal(n, err)
	}
	if got := counts(t, p); got["https://a.example/"] != 1 || got["https://b.example/"] != 2 {
		t.Fatalf("%v", got)
	}
	if n, err := RepairCounts(p); err != nil || n != 0 {
		t.Fatal("again:", n, err)
	}
	if n, err := RepairCounts(fixture(t, 99, `UPDATE moz_places SET foreign_count=0;`+twoPages)); err != nil || n != 0 {
		t.Fatal("unknown schema must be left alone:", n, err)
	}
	if n, err := RepairCounts(filepath.Join(t.TempDir(), "none.sqlite")); err == nil && n != 0 {
		t.Fatal("no file:", n)
	}
}
