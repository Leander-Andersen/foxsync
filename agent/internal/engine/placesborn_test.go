package engine

// Firefox finds its places.sqlite damaged: it sets it aside as places.sqlite.corrupt and starts an empty one (DESIGN
// section 86). Or somebody removed the file. Nobody deleted a page or a bookmark, so nothing goes away anywhere.

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"foxsync/internal/fsutil"
	"foxsync/internal/state"
)

func TestAStartedOverHistoryDeletesNothing(t *testing.T) {
	for _, how := range []string{"damaged", "removed"} {
		t.Run(how, func(t *testing.T) { startedOver(t, how) })
	}
}

func startedOver(t *testing.T, how string) {
	r := newStickRig(t)
	open := func(m state.Mapping) *sql.DB {
		db, err := sql.Open("sqlite", fsutil.SQLiteURI(filepath.Join(m.Path, "places.sqlite"), nil))
		if err != nil {
			t.Fatal(err)
		}
		return db
	}
	exec := func(m state.Mapping, q string) {
		db := open(m)
		defer db.Close()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	visits := func(m state.Mapping) (n, b int) {
		db := open(m)
		defer db.Close()
		_ = db.QueryRow(`SELECT (SELECT COUNT(*) FROM moz_historyvisits),(SELECT COUNT(*) FROM moz_bookmarks WHERE type=1)`).Scan(&n, &b)
		return
	}
	const hist = `CREATE TABLE moz_historyvisits (id INTEGER PRIMARY KEY, from_visit INTEGER, place_id INTEGER, visit_date INTEGER, visit_type INTEGER, session INTEGER);`
	const fill = `WITH RECURSIVE n(i) AS (SELECT 100 UNION ALL SELECT i+1 FROM n WHERE i<1099) INSERT INTO moz_places (id,url,guid,url_hash,visit_count,last_visit_date,frecency) SELECT i,'https://p'||i||'.example.org/',printf('PAGE%08d',i),i,1,1000000,100 FROM n;
	INSERT INTO moz_historyvisits (place_id,visit_date,visit_type) SELECT id,1000000,1 FROM moz_places WHERE id>=100;`
	sync := func(e *Engine, m state.Mapping) {
		if o := e.syncProfile(r.ctx, m); o.Err != nil || o.Conflict != nil {
			t.Fatal(o.Err, o.Conflict)
		}
	}
	writePlaces(t, r.ma, true)
	exec(r.ma, hist+fill)
	writePlaces(t, r.mb, false)
	exec(r.mb, hist)
	sync(r.a, r.ma)
	if _, err := r.b.FirstTransfer(r.ctx, r.mb, "merge"); err != nil {
		t.Fatal(err)
	}
	sync(r.b, r.mb)
	sync(r.a, r.ma)
	n, b := visits(r.mb)
	t.Logf("in sync: B has %d visits, %d bookmarks", n, b)
	if n < 1000 {
		t.Fatal("setup")
	}
	p := filepath.Join(r.ma.Path, "places.sqlite")
	if err := os.Rename(p, p+".corrupt"); err != nil {
		t.Fatal(err)
	}
	if how == "damaged" {
		time.Sleep(5 * time.Millisecond)
		writePlaces(t, r.ma, false)
		exec(r.ma, hist+fmt.Sprintf(`UPDATE moz_bookmarks SET dateAdded=%d WHERE guid='root________';
			INSERT INTO moz_places (id,url,guid,url_hash,visit_count,last_visit_date,frecency) VALUES (50,'https://since.example.org/','PLACESINCE50',50,1,2000000,100);
			INSERT INTO moz_historyvisits (place_id,visit_date,visit_type) VALUES (50,2000000,1);`, time.Now().UnixMicro()))
	}
	for range 2 {
		sync(r.a, r.ma)
		sync(r.b, r.mb)
	}
	want := n
	if how == "damaged" {
		want++ // the page visited since
	}
	for name, m := range map[string]state.Mapping{"A": r.ma, "B": r.mb} {
		if n2, b2 := visits(m); n2 != want || b2 != b {
			t.Errorf("%s has %d visits (want %d) and %d bookmarks (want %d)", name, n2, want, b2, b)
		}
	}
	// from here on it is an ordinary database again: what is deleted in it is deleted everywhere
	exec(r.ma, `DELETE FROM moz_bookmarks WHERE type=1`)
	sync(r.a, r.ma)
	sync(r.b, r.mb)
	if _, b2 := visits(r.mb); b2 != 0 {
		t.Errorf("a bookmark deleted on A later is still on B")
	}
}
