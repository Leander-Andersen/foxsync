package engine

// Two computers; the page row of a synced, never visited bookmark is removed on B with the
// very statement real Firefox runs every three minutes (PlacesExpiration.sys.mjs QUERY_FIND_URIS_TO_EXPIRE, after it
// recomputed the frecency). Then B syncs, then A syncs.

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"foxsync/internal/fsutil"
	"foxsync/internal/places"
	"foxsync/internal/state"
)

const bmHist = `CREATE TABLE moz_historyvisits (id INTEGER PRIMARY KEY, from_visit INTEGER, place_id INTEGER, visit_date INTEGER, visit_type INTEGER, session INTEGER);`

func bmVisit(id, url, at string) string {
	return `INSERT INTO moz_places (id,url,guid,url_hash,visit_count,last_visit_date,frecency) VALUES (` + id + `,'` + url + `','` + "PLACEROW00" + id + `',` + id + `,1,` + at + `,100);
	INSERT INTO moz_historyvisits (place_id,visit_date,visit_type) VALUES (` + id + `,` + at + `,1);`
}

func TestSyncedBookmarkSurvivesFirefoxExpiration(t *testing.T) {
	for _, family := range []string{"waterfox", "firefox"} { // B's browser; A has Firefox
		t.Run(family, func(t *testing.T) {
			r := newStickRig(t)
			exec := func(path, q string) {
				t.Helper()
				db, err := sql.Open("sqlite", fsutil.SQLiteURI(filepath.Join(path, "places.sqlite"), nil))
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				if _, err := db.Exec(q); err != nil {
					t.Fatal(err)
				}
			}
			count := func(path string) (n int) {
				db, _ := sql.Open("sqlite", fsutil.SQLiteURI(filepath.Join(path, "places.sqlite"), nil))
				defer db.Close()
				n = -99
				_ = db.QueryRow(`SELECT foreign_count FROM moz_places WHERE url='https://example.org/'`).Scan(&n)
				return
			}
			has := func(p string) bool {
				tr, err := places.Extract(filepath.Join(p, "places.sqlite"))
				if err != nil {
					t.Fatal(err)
				}
				return tr.Nodes["bmShop000001"].URL != ""
			}
			sync := func(e *Engine, m state.Mapping) {
				t.Helper()
				if o := e.syncProfile(r.ctx, m); o.Err != nil || o.Conflict != nil {
					t.Fatal(o.Err, o.Conflict)
				}
			}
			if family == "waterfox" {
				r.mb.Family = "waterfox"
				r.b.Cfg.Mappings[0].Family = "waterfox"
			}
			// both computers are in sync without the bookmark
			for _, m := range []state.Mapping{r.ma, r.mb} {
				writePlaces(t, m, false)
				exec(m.Path, `DELETE FROM moz_places;`+bmHist+bmVisit("11", "https://both.example.org/", "1000000"))
				setK(t, m, "orig", 0)
			}
			sync(r.a, r.ma)
			if _, err := r.b.FirstTransfer(r.ctx, r.mb, "merge"); err != nil {
				t.Fatal(err)
			}
			sync(r.b, r.mb)
			sync(r.a, r.ma)
			// A: the user bookmarks a page (Firefox's temporary trigger counts it). B: the user browses somewhere, a bit later.
			exec(r.ma.Path, `INSERT INTO moz_places (id,url,guid,url_hash,foreign_count) VALUES (21,'https://example.org/','SHOPSHOPSHOP',21,1);
			 INSERT INTO moz_bookmarks (type,fk,parent,position,title,dateAdded,lastModified,guid) VALUES (1,21,3,0,'Shop',11,21,'bmShop000001');`)
			sync(r.a, r.ma)
			time.Sleep(1100 * time.Millisecond)
			exec(r.mb.Path, bmVisit("31", "https://onlyb.example.org/", "3000000"))
			sync(r.b, r.mb)
			if !has(r.mb.Path) {
				t.Fatal("setup: B did not receive the bookmark")
			}
			t.Logf("B has the bookmark; foreign_count of its page on B = %d (Firefox itself would have 1)", count(r.mb.Path))
			// what Firefox does within minutes: recompute the frecency, then QUERY_FIND_URIS_TO_EXPIRE + QUERY_EXPIRE_URIS
			exec(r.mb.Path, `UPDATE moz_places SET frecency=0 WHERE frecency=-1;
			 DELETE FROM moz_places WHERE id IN (SELECT h.id FROM moz_places h LEFT JOIN moz_historyvisits v ON h.id=v.place_id
			  WHERE h.last_visit_date IS NULL AND h.foreign_count=0 AND v.id IS NULL AND frecency<>-1)`)
			sync(r.b, r.mb)
			sync(r.a, r.ma)
			_, bm, tombs := headManifestOf(t, r)
			t.Logf("server: node %v tombstone %v; still on A: %v", bm["bmShop000001"], tombs["bmShop000001"], has(r.ma.Path))
			if bm["bmShop000001"] == nil || !has(r.ma.Path) {
				t.Error("nobody deleted the bookmark, but it is gone from the server and from the computer it was made on")
			}
		})
	}
}
