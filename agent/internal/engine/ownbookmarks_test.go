package engine

// The synced bookmarks still wait (BookmarksPending), the user made a bookmark of their own meanwhile, and
// then a newer places.sqlite is applied: by hand (only the browser's own layer, whose places.sqlite has neither bookmark), by a sync because
// the other computer has newer history, and by one that brings newer bookmarks too. Nothing may be lost afterwards.

import (
	"database/sql"
	"path/filepath"
	"testing"

	"foxsync/internal/fsutil"
	"foxsync/internal/state"
)

func TestOwnBookmarksSurviveARestoreWhileTheSyncedOnesWait(t *testing.T) {
	for _, how := range []string{"by hand", "by a sync", "by a sync with bookmarks"} {
		r := newStickRig(t)
		exec := func(m state.Mapping, q string) {
			t.Helper()
			db, err := sql.Open("sqlite", fsutil.SQLiteURI(filepath.Join(m.Path, "places.sqlite"), nil))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if _, err := db.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
		const hist = `CREATE TABLE moz_historyvisits (id INTEGER PRIMARY KEY, from_visit INTEGER, place_id INTEGER, visit_date INTEGER, visit_type INTEGER, session INTEGER);`
		writePlaces(t, r.ma, true)
		exec(r.ma, hist)
		syncBoth(t, r)
		joined(t, r)
		writePlaces(t, r.mb, false)
		exec(r.mb, hist+`INSERT INTO moz_places (id,url,guid,url_hash,foreign_count) VALUES (40,'https://mine.example.org/','PLACEMINE040',40,1);
		 INSERT INTO moz_bookmarks (id,type,fk,parent,position,title,guid,dateAdded,lastModified) VALUES (40,1,40,4,0,'Mine','bookmarkMine',1,1);`)
		r.mb.BookmarksPending = true
		if err := r.b.updateCfg(func(c *state.Config) error { c.SetMapping(r.mb); return nil }); err != nil {
			t.Fatal(err)
		}
		if how == "by hand" {
			_, err := r.b.RestoreProfile(r.ctx, r.mb, RestoreOpts{Layers: []string{"firefox"}})
			t.Log(how, err, "still pending:", r.b.freshMapping(r.mb).BookmarksPending)
		} else {
			exec(r.ma, `INSERT INTO moz_places (id,url,guid,url_hash,visit_count,last_visit_date) VALUES (31,'https://onlya.example.org/','PLACEROW0031',31,1,3000000);
			 INSERT INTO moz_historyvisits (place_id,visit_date,visit_type) VALUES (31,3000000,1);`)
			if how == "by a sync with bookmarks" {
				exec(r.ma, `UPDATE moz_bookmarks SET title='Shop 2', lastModified=lastModified+1000000 WHERE guid='bmShop000001'`)
			}
			if o := r.a.SyncProfile(r.ctx, r.ma); o.Err != nil {
				t.Fatal(o.Err)
			}
			o := r.b.SyncProfile(r.ctx, r.mb)
			t.Log(how, o.Err, o.Note, "still pending:", r.b.freshMapping(r.mb).BookmarksPending)
		}
		for i := 0; i < 3; i++ {
			for _, x := range []struct {
				e *Engine
				m state.Mapping
			}{{r.b, r.b.freshMapping(r.mb)}, {r.a, r.ma}} {
				if o := x.e.SyncProfile(r.ctx, x.m); o.Err != nil {
					t.Error(o.Err)
				}
			}
			_, _ = r.b.ResolveBookmarksPending(r.ctx, r.b.freshMapping(r.mb))
		}
		_, bm, tombs := headManifestOf(t, r)
		for _, g := range []string{"bmShop000001", "bookmarkMine"} {
			if bm[g] == nil {
				t.Errorf(how+": %s is gone from the account (tombstone %v)", g, tombs[g])
			}
			for name, m := range map[string]state.Mapping{"A": r.ma, "B": r.mb} {
				db, _ := sql.Open("sqlite", fsutil.SQLiteURI(filepath.Join(m.Path, "places.sqlite"), nil))
				var n int
				_ = db.QueryRow(`SELECT COUNT(*) FROM moz_bookmarks WHERE guid=?`, g).Scan(&n)
				db.Close()
				if n != 1 {
					t.Errorf(how+": %s is not on %s", g, name)
				}
			}
		}
	}
}
