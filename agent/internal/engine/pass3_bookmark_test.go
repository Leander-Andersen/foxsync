package engine

import (
	"database/sql"
	"path/filepath"
	"testing"

	"foxsync/internal/fsutil"
	"foxsync/internal/state"
)

func bmExec(t *testing.T, m state.Mapping, q string) {
	db, err := sql.Open("sqlite", fsutil.SQLiteURI(filepath.Join(m.Path, "places.sqlite"), nil))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(q); err != nil {
		t.Fatal(err)
	}
}

func headHasShop(t *testing.T, r *stickRig) bool {
	hm := headMan(t, r)
	if hm.Bookmarks == nil {
		return false
	}
	_, ok := hm.Bookmarks.Nodes["bmShop000001"]
	return ok
}

// Bookmark delete-vs-change, owner keeps the deletion; the stale computer's node differs only in position/modified.
func TestBookmarkDeleteDecisionSurvivesPositionShift(t *testing.T) {
	t.Parallel()
	for _, shift := range []bool{false, true} {
		r := newStickRig(t)
		writePlaces(t, r.ma, true)
		if _, err := r.a.pushStaged(r.ctx, r.ma, nil, nil); err != nil {
			t.Fatal(err)
		}
		writePlaces(t, r.mb, true)
		for _, l := range layersOf(r.ma) {
			s, _ := r.a.St.Base(r.ma.Key(), l.Name)
			_ = r.b.St.SetBase(r.mb.Key(), l.Name, s)
		}
		bmExec(t, r.ma, `DELETE FROM moz_bookmarks WHERE guid='bmShop000001'`)
		if _, err := r.a.pushStaged(r.ctx, r.ma, nil, nil); err != nil {
			t.Fatal(err)
		}
		bmExec(t, r.mb, `UPDATE moz_bookmarks SET title='Shop B', lastModified=5000000000 WHERE guid='bmShop000001'`)
		release := holdProfileOpen(t, r.mb.Path)
		res, err := r.b.pushStaged(r.ctx, r.mb, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("B merge %v, head has bookmark=%v", res[0].Status, headHasShop(t, r))
		cv := r.open(t, r.a)
		var id, snap string
		for _, c := range cv {
			if c.Kind == "bookmark" {
				id, snap = c.ID, c.Snapshot
			}
		}
		if id == "" {
			t.Fatalf("no bookmark conflict: %+v", cv)
		}
		if _, err := r.a.ResolveConflicts(r.ctx, r.ma.LogicalID, "common", snap, map[string]string{id: "keep_other"}); err != nil {
			t.Fatal(err)
		}
		t.Logf("after keep_other head has bookmark=%v", headHasShop(t, r))
		r.b.St.DropFoldedAll(r.mb.Key())
		if shift {
			bmExec(t, r.mb, `INSERT INTO moz_places (id,url,guid) VALUES (99,'https://x.example/','plc000000099'); INSERT INTO moz_bookmarks (id,type,fk,parent,position,title,dateAdded,lastModified,guid) VALUES (99,1,99,3,0,'X',12,22,'bmX000000001'); UPDATE moz_bookmarks SET position=1 WHERE guid='bmShop000001'`)
		}
		hm := headMan(t, r)
		for _, d := range hm.Decided {
			t.Logf("decided %s %s parts=%v other=%s", d.Kind, d.Key, d.Parts, d.Other)
		}
		out := r.b.syncProfile(r.ctx, r.mb)
		t.Logf("sync pushed %+v", out.Pushed)
		if out.Err != nil {
			t.Fatal(out.Err)
		}
		if headHasShop(t, r) {
			t.Errorf("shift=%v: the decided deletion was undone", shift)
		}
		release()
	}
}
