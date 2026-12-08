package places

import (
	"database/sql"
	"path/filepath"
	"testing"
)

// The loser's address-bar input history and keywords come along with the union (they used to be dropped).
func TestMergeHistoryUnionsInputHistoryAndKeywords(t *testing.T) {
	mk := func(name, rows string) string {
		p := filepath.Join(t.TempDir(), name)
		db, err := sql.Open("sqlite", "file:"+p)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec(`
CREATE TABLE moz_places (id INTEGER PRIMARY KEY, url LONGVARCHAR, title LONGVARCHAR, rev_host LONGVARCHAR, visit_count INTEGER DEFAULT 0, hidden INTEGER DEFAULT 0 NOT NULL, typed INTEGER DEFAULT 0 NOT NULL, frecency INTEGER DEFAULT -1 NOT NULL, last_visit_date INTEGER, guid TEXT, foreign_count INTEGER DEFAULT 0 NOT NULL, url_hash INTEGER DEFAULT 0 NOT NULL, origin_id INTEGER, recalc_frecency INTEGER NOT NULL DEFAULT 0);
CREATE TABLE moz_origins (id INTEGER PRIMARY KEY, prefix TEXT NOT NULL, host TEXT NOT NULL, frecency INTEGER NOT NULL, UNIQUE (prefix, host));
CREATE TABLE moz_historyvisits (id INTEGER PRIMARY KEY, from_visit INTEGER, place_id INTEGER, visit_date INTEGER, visit_type INTEGER, session INTEGER, source INTEGER DEFAULT 0 NOT NULL);
CREATE TABLE moz_inputhistory (place_id INTEGER NOT NULL, input LONGVARCHAR NOT NULL, use_count INTEGER, PRIMARY KEY (place_id, input));
CREATE TABLE moz_keywords (id INTEGER PRIMARY KEY AUTOINCREMENT, keyword TEXT UNIQUE, place_id INTEGER, post_data TEXT);
` + rows + `PRAGMA user_version = 86;`); err != nil {
			t.Fatal(err)
		}
		return p
	}
	win := mk("w.sqlite", `INSERT INTO moz_places (id,url,guid,url_hash,visit_count,last_visit_date) VALUES (1,'https://a.example/','AAAAAAAAAAAA',1,1,100);
INSERT INTO moz_historyvisits (place_id,visit_date,visit_type) VALUES (1,100,1);
INSERT INTO moz_inputhistory VALUES (1,'a',1);`)
	lose := mk("l.sqlite", `INSERT INTO moz_places (id,url,guid,url_hash,visit_count,last_visit_date) VALUES (1,'https://a.example/','AAAAAAAAAAAA',1,2,300),(2,'https://b.example/x','BBBBBBBBBBBB',2,1,200);
INSERT INTO moz_historyvisits (place_id,visit_date,visit_type) VALUES (1,100,1),(1,300,1),(2,200,1);
INSERT INTO moz_inputhistory VALUES (1,'a',1),(1,'exa',2),(2,'b.ex',1);
INSERT INTO moz_keywords (keyword,place_id) VALUES ('bx',2);`)
	out := filepath.Join(t.TempDir(), "o.sqlite")
	if _, err := MergeHistory(win, lose, out); err != nil {
		t.Fatal(err)
	}
	db, _ := sql.Open("sqlite", "file:"+out+"?mode=ro")
	defer db.Close()
	var ni, nk int
	var kwurl string
	db.QueryRow(`SELECT COUNT(*) FROM moz_inputhistory`).Scan(&ni)
	db.QueryRow(`SELECT COUNT(*) FROM moz_keywords`).Scan(&nk)
	db.QueryRow(`SELECT p.url FROM moz_keywords k JOIN moz_places p ON p.id = k.place_id WHERE k.keyword='bx'`).Scan(&kwurl)
	if ni != 3 || nk != 1 || kwurl != "https://b.example/x" {
		t.Fatalf("input history rows %d (want 3), keywords %d (want 1) pointing at %q", ni, nk, kwurl)
	}
}
