package engine

// A bookmarks a page and syncs; B, who had browsed meanwhile, merges (the merged
// places.sqlite of the firefox layer is B's file, without A's bookmark; the bookmark is in the common layer). A applies that
// merge, but that stops half-way: places.sqlite is already replaced, the bookmarks are not yet written into it.
// A's next, good sync must not turn that into "A deleted the bookmark".

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"foxsync/internal/fsutil"
	"foxsync/internal/state"
)

func TestPartWayApplyKeepsBookmarks(t *testing.T) {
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
	sync := func(e *Engine, m state.Mapping) {
		t.Helper()
		if o := e.syncProfile(r.ctx, m); o.Err != nil || o.Conflict != nil {
			t.Fatal(o.Err, o.Conflict)
		}
	}
	hist := `CREATE TABLE moz_historyvisits (id INTEGER PRIMARY KEY, from_visit INTEGER, place_id INTEGER, visit_date INTEGER, visit_type INTEGER, session INTEGER);`
	for _, m := range []state.Mapping{r.ma, r.mb} {
		writePlaces(t, m, false)
		exec(m.Path, hist)
		setK(t, m, "orig", 0)
	}
	sync(r.a, r.ma)
	if _, err := r.b.FirstTransfer(r.ctx, r.mb, "merge"); err != nil {
		t.Fatal(err)
	}
	sync(r.b, r.mb)
	sync(r.a, r.ma)
	exec(r.ma.Path, `INSERT INTO moz_bookmarks (type,fk,parent,position,title,dateAdded,lastModified,guid) VALUES (1,1,3,0,'Shop',11,21,'bmShop000001')`)
	sync(r.a, r.ma)
	time.Sleep(1100 * time.Millisecond)
	exec(r.mb.Path, `INSERT INTO moz_places (id,url,guid,url_hash,visit_count,last_visit_date) VALUES (31,'https://onlyb.example.org/','PLACEROW0031',31,1,3000000);
	 INSERT INTO moz_historyvisits (place_id,visit_date,visit_type) VALUES (31,3000000,1);`)
	if err := os.WriteFile(filepath.Join(r.mb.Path, "zlast.dat"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(r.mb.Path, "notes"), 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(r.mb.Path, "x.sqlite"), []byte("something B has"), 0o600)
	_ = os.WriteFile(filepath.Join(r.mb.Path, "suggest-test.db"), []byte("something else B has"), 0o600)
	if _, err := r.b.pushStaged(r.ctx, r.mb, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, bm, _ := headManifestOf(t, r); bm["bmShop000001"] == nil {
		t.Fatal("setup: the merge lost the bookmark")
	}
	// A's apply fails on a file after places.sqlite (here a folder is in the way; in real life a full disk, a file another
	// program holds on Windows, or the power goes)
	if err := os.MkdirAll(filepath.Join(r.ma.Path, "x.sqlite", "in-the-way"), 0o700); err != nil {
		t.Fatal(err)
	}
	o := r.a.syncProfile(r.ctx, r.ma)
	t.Log("first sync:", o.Err)
	if o.Err == nil {
		t.Skip("the apply did not fail")
	}
	_ = os.RemoveAll(filepath.Join(r.ma.Path, "x.sqlite")) // the obstacle is gone
	t.Log("bookmarks marked as pending:", r.a.freshMapping(r.ma).BookmarksPending)
	sync(r.a, r.ma)
	_, bm, tombs := headManifestOf(t, r)
	if bm["bmShop000001"] == nil {
		t.Errorf("nobody deleted the bookmark, but the server now has it deleted (tombstone %v)", tombs["bmShop000001"])
	}
}
