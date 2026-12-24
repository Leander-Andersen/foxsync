package engine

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

// A sync that merges the browser's own layer (history) and then takes the other computer's bookmarks writes places.sqlite
// twice. The second write is foxsync's own: the next sync has nothing to upload.
func TestMergeThenBookmarksUploadsOnce(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	writePlaces(t, r.ma, true)
	writePlaces(t, r.mb, true)
	for _, m := range []state.Mapping{r.ma, r.mb} {
		bmExec(t, m, `CREATE TABLE moz_origins (id INTEGER PRIMARY KEY, prefix TEXT NOT NULL, host TEXT NOT NULL, frecency INTEGER NOT NULL, UNIQUE (prefix, host));
CREATE TABLE moz_historyvisits (id INTEGER PRIMARY KEY, from_visit INTEGER, place_id INTEGER, visit_date INTEGER, visit_type INTEGER, session INTEGER, source INTEGER DEFAULT 0 NOT NULL, triggeringPlaceId INTEGER);`)
	}
	syncBoth(t, r)
	joined(t, r)
	visit := func(n int) string {
		return fmt.Sprintf(`INSERT INTO moz_historyvisits (from_visit,place_id,visit_date,visit_type,session) SELECT 0,id,%d,1,0 FROM moz_places WHERE url LIKE 'http%%' LIMIT 1`, 1700000000000000+n)
	}
	bmExec(t, r.ma, `UPDATE moz_bookmarks SET title='Shop A', lastModified=5000000000 WHERE guid='bmShop000001'`)
	bmExec(t, r.ma, visit(1))
	if out := r.a.SyncProfile(r.ctx, r.ma); out.Err != nil || out.Conflict != nil {
		t.Fatal(out.Err, out.Conflict)
	}
	bmExec(t, r.mb, visit(2))
	for i := 0; i < 3; i++ {
		out := r.b.syncProfile(r.ctx, r.mb)
		if out.Err != nil || out.Conflict != nil {
			t.Fatal(out.Err, out.Conflict)
		}
		for _, p := range out.Pushed {
			t.Log("round", i, p.Layer, p.Status, p.Detail)
			if i > 0 && p.Status != StUnchanged {
				t.Errorf("round %d: %s is %v although nobody changed anything", i, p.Layer, p.Status)
			}
		}
	}
}

// A database with the base's rows in other bytes (b.6 uploaded raw files) is no change, also when the file index knows
// it from the last sync.
func TestSameRowsStayNoChangeWithTheIndex(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	const db = "content-prefs.sqlite"
	for _, m := range []state.Mapping{r.ma, r.mb} {
		dbExec(t, m, db, `CREATE TABLE prefs (id INTEGER PRIMARY KEY, v TEXT); INSERT INTO prefs VALUES (1,'x')`)
	}
	syncBoth(t, r)
	joined(t, r)
	sync := func(e *Engine, m state.Mapping) map[string]string {
		t.Helper()
		old := time.Now().Add(-time.Hour) // a file written just now is not taken from the index
		des, _ := os.ReadDir(m.Path)
		for _, d := range des {
			if fi, err := d.Info(); err == nil && time.Since(fi.ModTime()) < 10*time.Second {
				_ = os.Chtimes(filepath.Join(m.Path, d.Name()), old, old)
			}
		}
		out := e.syncOnce(r.ctx, m)
		if out.Err != nil || out.Conflict != nil {
			t.Fatal(out.Err, out.Conflict)
		}
		got := map[string]string{}
		for _, p := range out.Pushed {
			got[p.Layer] = p.Status
		}
		return got
	}
	// The server's head and B's base: the same rows as B has, uploaded as the raw file. The usual form of these rows is on
	// the server too, from an earlier snapshot, so no missing chunk makes the push start over without the index.
	dbExec(t, r.ma, db, `INSERT INTO prefs VALUES (2,'y')`)
	sync(r.a, r.ma)
	dbExec(t, r.ma, db, `DELETE FROM prefs WHERE id=2`)
	sync(r.a, r.ma)
	dbExec(t, r.ma, db, `INSERT INTO prefs VALUES (2,'y')`)
	st, err := r.a.stage(r.ma, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(r.ma.Path, db))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(st.Files[db].StagePath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	st.Files[db].Size = int64(len(raw))
	for _, l := range layersOf(r.ma) {
		if _, err := r.a.pushLayer(r.ctx, r.ma, st, l, r.a.headsAhead(r.ctx, r.ma)); err != nil {
			t.Fatal(err)
		}
	}
	st.Cleanup()
	sync(r.b, r.mb)
	if got := sync(r.b, r.mb); got["firefox"] != StUnchanged {
		t.Fatalf("first look: %v", got)
	}
	dbExec(t, r.ma, db, `INSERT INTO prefs VALUES (3,'from A')`)
	if got := sync(r.a, r.ma); got["firefox"] != StPushed {
		t.Fatalf("A: %v", got)
	}
	touched := time.Now().Add(-time.Minute) // the browser only wrote its settings again
	if err := os.Chtimes(filepath.Join(r.mb.Path, "prefs.js"), touched, touched); err != nil {
		t.Fatal(err)
	}
	if got := sync(r.b, r.mb); got["firefox"] != StBehind {
		t.Fatalf("B changed nothing, yet its firefox layer is %v", got)
	}
}

func dbExec(t *testing.T, m state.Mapping, file, q string) {
	t.Helper()
	db, err := sql.Open("sqlite", fsutil.SQLiteURI(filepath.Join(m.Path, file), nil))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(q); err != nil {
		t.Fatal(err)
	}
}
