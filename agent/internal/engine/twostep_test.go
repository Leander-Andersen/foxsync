package engine

import (
	"fmt"
	"testing"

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
