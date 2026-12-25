package engine

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"

	"foxsync/internal/fsutil"
	"foxsync/internal/merge"
	"foxsync/internal/places"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

// A renames a bookmark folder and adds a bookmark to it, B deletes the folder. The folder is kept and a conflict listed;
// "Use other side" (delete it after all) must work, with what was added moved to "Other bookmarks".
func TestDeletedFolderChosenInAConflict(t *testing.T) {
	t.Parallel()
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
	exec(r.ma, hist+`INSERT INTO moz_bookmarks (id,type,parent,position,title,guid,dateAdded,lastModified) VALUES (50,2,(SELECT id FROM moz_bookmarks WHERE guid='toolbar_____'),5,'Trips','folderTrips1',1000000,1000000);
	 INSERT INTO moz_bookmarks (id,type,fk,parent,position,title,guid,dateAdded,lastModified) SELECT 51,1,fk,50,0,'Old','bookmarkOld1',1000000,1000000 FROM moz_bookmarks WHERE type=1 LIMIT 1;`)
	writePlaces(t, r.mb, false)
	exec(r.mb, hist)
	syncRig(t, r, "A")
	if _, err := r.b.FirstTransfer(r.ctx, r.mb, "merge"); err != nil {
		t.Fatal(err)
	}
	syncRig(t, r, "B", "A")
	exec(r.ma, `UPDATE moz_bookmarks SET title='Trips 2027', lastModified=1893456000000000 WHERE guid='folderTrips1';
	 INSERT INTO moz_bookmarks (id,type,fk,parent,position,title,guid,dateAdded,lastModified) SELECT 60,1,fk,(SELECT id FROM moz_bookmarks WHERE guid='folderTrips1'),1,'New','bookmarkNew1',1893456000000000,1893456000000000 FROM moz_bookmarks WHERE type=1 LIMIT 1;`)
	exec(r.mb, `DELETE FROM moz_bookmarks WHERE guid IN ('folderTrips1','bookmarkOld1')`)
	syncRig(t, r, "A", "B")
	cv := r.open(t, r.b)
	if len(cv) != 1 || cv[0].Kind != "bookmark" || !cv[0].CanSwap {
		t.Fatalf("setup: conflicts %+v", cv)
	}
	if _, err := r.b.ResolveConflicts(r.ctx, r.ma.LogicalID, "common", cv[0].Snapshot, map[string]string{cv[0].ID: "keep_other"}); err != nil {
		t.Fatalf("Use other side: %v", err)
	}
	syncRig(t, r, "B", "A", "B")
	_, _, man, err := r.b.LoadHeadManifest(r.ctx, r.ma.LogicalID, "common", r.head())
	if err != nil {
		t.Fatal(err)
	}
	n := man.Bookmarks.Nodes
	if _, there := n["folderTrips1"]; there || n["bookmarkNew1"].Parent != "unfiled_____" {
		t.Fatalf("folder %v, new bookmark %+v", there, n["bookmarkNew1"])
	}
}

// A bookmark that goes back into a folder that is gone by now, and two folders that were moved into each other.
func TestSwappedTreeIsRepaired(t *testing.T) {
	t.Parallel()
	node := func(parent string, kind int) places.Node {
		n := places.Node{Parent: parent, Type: kind, Title: "x"}
		if kind == places.TypeBookmark {
			n.URL = "https://example.org/"
		}
		return n
	}
	tree := func(nodes map[string]places.Node) *snapshot.Manifest {
		for g, p := range map[string]string{"root________": "", "menu________": "root________", "toolbar_____": "root________", "unfiled_____": "root________", "mobile______": "root________"} {
			nodes[g] = places.Node{Parent: p, Type: places.TypeFolder}
		}
		return &snapshot.Manifest{Bookmarks: &places.Tree{Nodes: nodes}}
	}
	other := func(n places.Node) json.RawMessage { b, _ := json.Marshal(n); return b }
	swap := func(man *snapshot.Manifest, key string, n places.Node) {
		t.Helper()
		if err := swapIn(man, snapshot.ConflictEntry{Kind: "bookmark", Key: key, Other: other(n)}); err != nil {
			t.Fatal(err)
		}
	}

	man := tree(map[string]places.Node{})
	swap(man, "bookmarkGone", node("folderGone01", places.TypeBookmark))
	merge.FixTree(man.Bookmarks)
	if p := man.Bookmarks.Nodes["bookmarkGone"].Parent; p != "unfiled_____" {
		t.Fatalf("parent %q", p)
	}

	man = tree(map[string]places.Node{"folderOne001": node("toolbar_____", places.TypeFolder), "folderTwo001": node("folderOne001", places.TypeFolder)})
	swap(man, "folderOne001", node("folderTwo001", places.TypeFolder))
	merge.FixTree(man.Bookmarks)
	n := man.Bookmarks.Nodes
	if n["folderOne001"].Parent != "unfiled_____" && n["folderTwo001"].Parent != "unfiled_____" {
		t.Fatalf("still a cycle: %+v %+v", n["folderOne001"], n["folderTwo001"])
	}
}
