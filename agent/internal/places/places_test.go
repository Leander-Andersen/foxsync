package places

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
)

const fixtureSchema = `
CREATE TABLE moz_places (id INTEGER PRIMARY KEY, url LONGVARCHAR, title LONGVARCHAR, rev_host LONGVARCHAR,
  visit_count INTEGER DEFAULT 0, hidden INTEGER DEFAULT 0 NOT NULL, typed INTEGER DEFAULT 0 NOT NULL,
  frecency INTEGER DEFAULT -1 NOT NULL, last_visit_date INTEGER, guid TEXT, foreign_count INTEGER DEFAULT 0 NOT NULL,
  url_hash INTEGER DEFAULT 0 NOT NULL);
CREATE TABLE moz_bookmarks (id INTEGER PRIMARY KEY, type INTEGER, fk INTEGER DEFAULT NULL, parent INTEGER,
  position INTEGER, title LONGVARCHAR, keyword_id INTEGER, folder_type TEXT, dateAdded INTEGER, lastModified INTEGER,
  guid TEXT, syncStatus INTEGER DEFAULT 0 NOT NULL, syncChangeCounter INTEGER DEFAULT 1 NOT NULL);
CREATE UNIQUE INDEX moz_bookmarks_guid_uniqueindex ON moz_bookmarks (guid);
CREATE TRIGGER moz_bookmarks_fc_ins AFTER INSERT ON moz_bookmarks WHEN NEW.fk NOT NULL
 BEGIN UPDATE moz_places SET foreign_count = foreign_count + 1 WHERE id = NEW.fk; END;
INSERT INTO moz_bookmarks (id,type,parent,position,guid,dateAdded,lastModified) VALUES
 (1,2,0,0,'root________',1,1),(2,2,1,0,'menu________',1,1),(3,2,1,1,'toolbar_____',1,1),(4,2,1,2,'unfiled_____',1,1),(5,2,1,3,'mobile______',1,1);
`

func fixture(t *testing.T, version int, extra string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "places.sqlite")
	db, err := sql.Open("sqlite", dsn(path, false))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	stmts := fixtureSchema + extra + "PRAGMA user_version = " + itoa(version) + ";"
	if _, err := db.Exec(stmts); err != nil {
		t.Fatal(err)
	}
	return path
}

func itoa(n int) string { return string(rune('0'+n/10%10)) + string(rune('0'+n%10)) }

const mark = `
INSERT INTO moz_places (id,url,title,rev_host,guid,url_hash) VALUES (1,'https://example.org/','Example','gro.elpmaxe.','AAAAAAAAAAAA',1),
  (2,'https://waterfox.net/','Waterfox','ten.xofretaw.','BBBBBBBBBBBB',2),(3,'place:type=6','Recent','', 'CCCCCCCCCCCC',3);
INSERT INTO moz_bookmarks (id,type,fk,parent,position,title,dateAdded,lastModified,guid) VALUES
 (6,2,NULL,3,0,'Dev',10,20,'folderDev001'),
 (7,1,1,3,1,'Example',11,21,'bmExample001'),
 (8,1,2,6,0,'WF',12,22,'bmWaterfox01'),
 (9,3,NULL,3,2,NULL,13,23,'separator001'),
 (10,1,3,2,0,'Recent smart',14,24,'smartquery01');
`

func TestExtract(t *testing.T) {
	p := fixture(t, 86, mark)
	tr, err := Extract(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := tr.Nodes["smartquery01"]; ok {
		t.Error("place: query must be skipped")
	}
	want := map[string]Node{
		"folderDev001": {Parent: "toolbar_____", Type: 2, Index: 0, Title: "Dev", Added: 10, Modified: 20},
		"bmExample001": {Parent: "toolbar_____", Type: 1, Index: 1, Title: "Example", URL: "https://example.org/", Added: 11, Modified: 21},
		"bmWaterfox01": {Parent: "folderDev001", Type: 1, Index: 0, Title: "WF", URL: "https://waterfox.net/", Added: 12, Modified: 22},
		"separator001": {Parent: "toolbar_____", Type: 3, Index: 2, Added: 13, Modified: 23},
	}
	for g, w := range want {
		if got := tr.Nodes[g]; got != w {
			t.Errorf("%s: got %+v want %+v", g, got, w)
		}
	}
	if b, f := tr.Counts(); b != 2 || f != 1 {
		t.Errorf("counts %d %d", b, f)
	}
	if tr.Nodes["root________"].Parent != "" || tr.Nodes["menu________"].Parent != "root________" {
		t.Error("roots wrong")
	}
	if err := tr.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestApplyAndSchemaGate(t *testing.T) {
	src := fixture(t, 86, mark)
	tr, _ := Extract(src)

	// target: different local bookmarks, unknown schema version
	dst := fixture(t, 98, `
INSERT INTO moz_places (id,url,title,rev_host,guid,url_hash) VALUES (1,'https://old.example/','Old','', 'OOOOOOOOOOOO',1),(2,'https://waterfox.net/','Waterfox','','BBBBBBBBBBBB',2);
INSERT INTO moz_bookmarks (type,fk,parent,position,title,dateAdded,lastModified,guid) VALUES (1,1,3,0,'Old',1,1,'bmOldLocal01'),(1,NULL,2,0,'q',1,1,'qqqqqqqqqqqq');
UPDATE moz_bookmarks SET fk=(SELECT id FROM moz_places WHERE url='place:x') WHERE guid='qqqqqqqqqqqq';`)
	if _, err := Apply(dst, tr); !errors.Is(err, ErrUnknownSchema) {
		t.Fatalf("unknown schema must be refused, got %v", err)
	}
	before, _ := Extract(dst)
	if _, ok := before.Nodes["bmOldLocal01"]; !ok {
		t.Fatal("refused apply must leave the db untouched")
	}

	KnownSchemas[98] = true
	defer delete(KnownSchemas, 98)
	res, err := Apply(dst, tr)
	if err != nil {
		t.Fatal(err)
	}
	if res.Inserted != 4 || res.Deleted < 1 {
		t.Errorf("result %+v", res)
	}
	after, err := Extract(dst)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := after.Nodes["bmOldLocal01"]; ok {
		t.Error("stale local bookmark survived")
	}
	for g, n := range tr.Nodes {
		if got := after.Nodes[g]; got != n {
			t.Errorf("%s: got %+v want %+v", g, got, n)
		}
	}
	if v, _ := UserVersion(dst); v != 98 {
		t.Errorf("user_version not preserved: %d", v)
	}
	// existing place row reused, not duplicated
	db, _ := sql.Open("sqlite", dsn(dst, true))
	defer db.Close()
	var n int
	db.QueryRow("SELECT COUNT(*) FROM moz_places WHERE url='https://waterfox.net/'").Scan(&n)
	if n != 1 {
		t.Errorf("duplicate place rows: %d", n)
	}
}

func TestBackupOfLiveWAL(t *testing.T) {
	src := fixture(t, 86, mark)
	db, _ := sql.Open("sqlite", dsn(src, false))
	defer db.Close()
	if _, err := db.Exec("PRAGMA journal_mode=WAL; INSERT INTO moz_places (url,guid) VALUES ('https://walrow.example/','WWWWWWWWWWWW');"); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "copy.sqlite")
	if err := Backup(src, dst); err != nil {
		t.Fatal(err)
	}
	cdb, _ := sql.Open("sqlite", dsn(dst, true))
	defer cdb.Close()
	var n int
	cdb.QueryRow("SELECT COUNT(*) FROM moz_places WHERE url='https://walrow.example/'").Scan(&n)
	if n != 1 {
		t.Fatal("WAL content missing from backup copy")
	}
}

func TestHashURLStable(t *testing.T) {
	if HashURL("https://example.org/") == HashURL("https://example.org/x") {
		t.Fatal("hash collision on trivial inputs")
	}
	if HashURL("https://example.org/")>>32 != HashURL("https://example.com/")>>32 {
		t.Fatal("same scheme must share the upper bits")
	}
}

func TestMergeHistoryUnion(t *testing.T) {
	mk := func(name string, places, visits string) string {
		p := filepath.Join(t.TempDir(), name)
		db, err := sql.Open("sqlite", "file:"+p)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		_, err = db.Exec(`
CREATE TABLE moz_places (id INTEGER PRIMARY KEY, url LONGVARCHAR, title LONGVARCHAR, rev_host LONGVARCHAR, visit_count INTEGER DEFAULT 0, hidden INTEGER DEFAULT 0 NOT NULL, typed INTEGER DEFAULT 0 NOT NULL, frecency INTEGER DEFAULT -1 NOT NULL, last_visit_date INTEGER, guid TEXT, foreign_count INTEGER DEFAULT 0 NOT NULL, url_hash INTEGER DEFAULT 0 NOT NULL, origin_id INTEGER, recalc_frecency INTEGER NOT NULL DEFAULT 0);
CREATE TABLE moz_origins (id INTEGER PRIMARY KEY, prefix TEXT NOT NULL, host TEXT NOT NULL, frecency INTEGER NOT NULL, UNIQUE (prefix, host));
CREATE TABLE moz_historyvisits (id INTEGER PRIMARY KEY, from_visit INTEGER, place_id INTEGER, visit_date INTEGER, visit_type INTEGER, session INTEGER, source INTEGER DEFAULT 0 NOT NULL);
` + places + visits + `PRAGMA user_version = 86;`)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	win := mk("w.sqlite",
		`INSERT INTO moz_places (id,url,guid,url_hash,visit_count,last_visit_date) VALUES (1,'https://a.example/','AAAAAAAAAAAA',1,1,100);`,
		`INSERT INTO moz_historyvisits (place_id,visit_date,visit_type) VALUES (1,100,1);`)
	lose := mk("l.sqlite",
		`INSERT INTO moz_places (id,url,guid,url_hash,visit_count,last_visit_date) VALUES (1,'https://a.example/','OTHERGUID001',1,2,300),(2,'https://b.example/x','BBBBBBBBBBBB',2,1,200);`,
		`INSERT INTO moz_historyvisits (place_id,visit_date,visit_type) VALUES (1,100,1),(1,300,1),(2,200,1);`)
	out := filepath.Join(t.TempDir(), "o.sqlite")
	st, err := MergeHistory(win, lose, out)
	if err != nil {
		t.Fatal(err)
	}
	if st.Places != 1 || st.Visits != 2 {
		t.Fatalf("stats %+v", st)
	}
	db, _ := sql.Open("sqlite", "file:"+out+"?mode=ro")
	defer db.Close()
	var np, nv, vc, last, origins int
	db.QueryRow(`SELECT COUNT(*) FROM moz_places`).Scan(&np)
	db.QueryRow(`SELECT COUNT(*) FROM moz_historyvisits`).Scan(&nv)
	db.QueryRow(`SELECT visit_count, last_visit_date FROM moz_places WHERE guid='AAAAAAAAAAAA'`).Scan(&vc, &last)
	db.QueryRow(`SELECT COUNT(*) FROM moz_origins`).Scan(&origins)
	if np != 2 || nv != 3 || vc != 2 || last != 300 || origins != 1 {
		t.Fatalf("places=%d visits=%d visit_count=%d last=%d origins=%d", np, nv, vc, last, origins)
	}
	// unknown schema is refused and leaves no output
	KnownSchemas[86] = false
	defer func() { KnownSchemas[86] = true }()
	if _, err := MergeHistory(win, lose, filepath.Join(t.TempDir(), "x.sqlite")); !errors.Is(err, ErrUnknownSchema) {
		t.Fatalf("want ErrUnknownSchema, got %v", err)
	}
}
