package engine

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"foxsync/internal/crypt"
	"foxsync/internal/fsutil"
	"foxsync/internal/state"
)

// An agent from before the decided list decodes a head with the struct it has (no decided field) and writes the
// conflicts list back (merge.Carry copies it on every push, even a fast-forward). A resolved conflict must not be in
// that list, or the old agent re-publishes it without the marker and it is open again on every new agent.
func TestResolvedEntryIsNotInTheListAnOldAgentRewrites(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	setK(t, r.ma, "from-A", 100*time.Second)
	if _, err := r.a.pushStaged(r.ctx, r.ma, nil, nil); err != nil {
		t.Fatal(err)
	}
	setK(t, r.mb, "from-B", 200*time.Second)
	if res, err := r.b.pushStaged(r.ctx, r.mb, nil, nil); err != nil || res[0].Status != StMerged {
		t.Fatalf("want a merge, got %+v %v", res, err)
	}
	r.resolve(t, r.a, "keep_current")
	_, raw, man, err := r.b.LoadHeadManifest(r.ctx, r.ma.LogicalID, "common", r.head()) // raw: the head as stored
	if err != nil {
		t.Fatal(err)
	}
	type oldEntry struct {
		Kind  string          `json:"kind"`
		Key   string          `json:"key"`
		Kept  string          `json:"kept"`
		Other json.RawMessage `json:"other"`
		At    int64           `json:"at"`
	}
	var old struct {
		Conflicts []oldEntry `json:"conflicts"`
	}
	if err := json.Unmarshal(raw, &old); err != nil {
		t.Fatal(err)
	}
	if len(old.Conflicts) != 0 {
		t.Fatalf("an old agent would re-publish %d resolved entries as open conflicts: %+v", len(old.Conflicts), old.Conflicts)
	}
	if len(man.Decided) != 1 {
		t.Fatalf("the decision must be kept in the decided list: %+v", man.Decided)
	}
}

// Merging against a lost base with the browser open must be folded, so the next rounds do not redo the keep-both merge.
func TestLostBaseWithOpenBrowserIsFolded(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	mk, _ := crypt.NewMasterKey()
	keys, err := crypt.DeriveKeys(mk)
	if err != nil {
		t.Fatal(err)
	}
	ms := &memServer{heads: map[string]string{}, snaps: map[string]map[string]any{}, blobs: map[string][]byte{}}
	srv := httptest.NewServer(ms.handler(t))
	defer srv.Close()
	a, ma := newDevice(t, srv, keys, "A")
	b, mb := newDevice(t, srv, keys, "B")
	writePrefs(t, ma, `"shared.pref", "1"`)
	if _, err := a.pushStaged(ctx, ma, nil, nil); err != nil {
		t.Fatal(err)
	}
	s1, _ := a.St.Base(ma.Key(), "common")
	writePrefs(t, mb, `"shared.pref", "1"`)
	_ = b.St.SetBase(mb.Key(), "common", s1)
	writePrefs(t, mb, `"shared.pref", "1"`, `"b.only", "from-B"`)
	if _, err := b.pushStaged(ctx, mb, nil, nil); err != nil {
		t.Fatal(err)
	}
	writePrefs(t, ma, `"shared.pref", "1"`, `"a.only", "from-A"`)
	ms.mu.Lock()
	delete(ms.snaps, s1)
	ms.mu.Unlock()
	release := holdProfileOpen(t, ma.Path)
	defer release()

	res, err := a.pushStaged(ctx, ma, nil, nil)
	if err != nil || len(res) == 0 || res[0].Status != StMerged {
		t.Fatalf("want a merge against the lost base, got %+v %v", res, err)
	}
	if f, ok := a.St.Folded(ma.Key(), "common"); !ok || f.Base != s1 {
		t.Fatalf("the merge against a lost base was not folded (record %+v %v)", f, ok)
	}
	a.Err.(*bytes.Buffer).Reset()
	head := ms.heads[ma.LogicalID+"/common"]
	for i := 0; i < 2; i++ {
		res, err := a.pushStaged(ctx, ma, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if res[0].Status == StMerged {
			t.Fatalf("round %d redid the merge although it was folded", i+2)
		}
		if h := ms.heads[ma.LogicalID+"/common"]; h != head {
			t.Fatalf("round %d committed again", i+2)
		}
	}
	if strings.Contains(a.Err.(*bytes.Buffer).String(), "no longer on the server") {
		t.Fatalf("the lost-base recovery ran again: %s", a.Err.(*bytes.Buffer).String())
	}
}

func headManifestOf(t *testing.T, r *stickRig) (prefs map[string]any, bm map[string]any, tombs map[string]int64) {
	t.Helper()
	_, _, man, err := r.b.LoadHeadManifest(r.ctx, r.ma.LogicalID, "common", r.head())
	if err != nil {
		t.Fatal(err)
	}
	if man.Bookmarks != nil {
		bm = map[string]any{}
		for g, n := range man.Bookmarks.Nodes {
			bm[g] = n
		}
		tombs = man.Bookmarks.Tombstones
	}
	return man.Prefs, bm, tombs
}

// After a fold, a pref changed in the still open browser is a change since the fold: it is pushed, not lost.
func TestPrefChangedAfterTheFoldIsPushed(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	setK(t, r.ma, "from-A", 100*time.Second)
	if _, err := r.a.pushStaged(r.ctx, r.ma, nil, nil); err != nil {
		t.Fatal(err)
	}
	setK(t, r.mb, "from-B", 200*time.Second)
	release := holdProfileOpen(t, r.mb.Path)
	defer release()
	if res, err := r.b.pushStaged(r.ctx, r.mb, nil, nil); err != nil || res[0].Status != StMerged {
		t.Fatalf("want a merge, got %+v %v", res, err)
	}
	if _, ok := r.b.St.Folded(r.mb.Key(), "common"); !ok {
		t.Fatal("no folded record")
	}
	writePrefs(t, r.mb, `"k", "from-B"`, `"shared.pref", "1"`, `"extra.pref", "later"`)
	if out := r.b.syncProfile(r.ctx, r.mb); out.Err != nil {
		t.Fatal(out.Err)
	}
	prefs, _, _ := headManifestOf(t, r)
	if prefs["extra.pref"] != "later" {
		t.Fatalf("the pref changed after the fold did not reach the head: %v", prefs)
	}
}

const bmSchema = `
CREATE TABLE moz_places (id INTEGER PRIMARY KEY, url LONGVARCHAR, title LONGVARCHAR, rev_host LONGVARCHAR,
  visit_count INTEGER DEFAULT 0, hidden INTEGER DEFAULT 0 NOT NULL, typed INTEGER DEFAULT 0 NOT NULL,
  frecency INTEGER DEFAULT -1 NOT NULL, last_visit_date INTEGER, guid TEXT, foreign_count INTEGER DEFAULT 0 NOT NULL,
  url_hash INTEGER DEFAULT 0 NOT NULL);
CREATE TABLE moz_bookmarks (id INTEGER PRIMARY KEY, type INTEGER, fk INTEGER DEFAULT NULL, parent INTEGER,
  position INTEGER, title LONGVARCHAR, keyword_id INTEGER, folder_type TEXT, dateAdded INTEGER, lastModified INTEGER,
  guid TEXT, syncStatus INTEGER DEFAULT 0 NOT NULL, syncChangeCounter INTEGER DEFAULT 1 NOT NULL);
CREATE UNIQUE INDEX moz_bookmarks_guid_uniqueindex ON moz_bookmarks (guid);
INSERT INTO moz_bookmarks (id,type,parent,position,guid,dateAdded,lastModified) VALUES
 (1,2,0,0,'root________',1,1),(2,2,1,0,'menu________',1,1),(3,2,1,1,'toolbar_____',1,1),(4,2,1,2,'unfiled_____',1,1),(5,2,1,3,'mobile______',1,1);
INSERT INTO moz_places (id,url,title,rev_host,guid,url_hash) VALUES (1,'https://example.org/','Shop','gro.elpmaxe.','AAAAAAAAAAAA',1);
INSERT INTO moz_bookmarks (id,type,fk,parent,position,title,dateAdded,lastModified,guid) VALUES (6,1,1,3,0,'Shop',11,21,'bmShop000001');
PRAGMA user_version = 86;
`

func writePlaces(t *testing.T, m state.Mapping, withBookmark bool) {
	t.Helper()
	p := filepath.Join(m.Path, "places.sqlite")
	for _, s := range []string{"", "-wal", "-shm"} {
		_ = os.Remove(p + s)
	}
	db, err := sql.Open("sqlite", fsutil.SQLiteURI(p, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	q := bmSchema
	if !withBookmark {
		q = strings.Replace(q, "INSERT INTO moz_bookmarks (id,type,fk,parent,position,title,dateAdded,lastModified,guid) VALUES (6,1,1,3,0,'Shop',11,21,'bmShop000001');", "", 1)
	}
	if _, err := db.Exec(q); err != nil {
		t.Fatal(err)
	}
}

// After a fold, a bookmark deleted in the still open browser is a deletion since the fold: it is deleted remotely too.
func TestBookmarkDeletedAfterTheFoldIsDeletedRemotely(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	// both computers hold the same bookmark; it is in the base
	writePlaces(t, r.ma, true)
	setK(t, r.ma, "orig", 0)
	if _, err := r.a.pushStaged(r.ctx, r.ma, nil, nil); err != nil {
		t.Fatal(err)
	}
	s1, _ := r.a.St.Base(r.ma.Key(), "common")
	f1, _ := r.a.St.Base(r.ma.Key(), "firefox") // places.sqlite lives in the firefox layer
	writePlaces(t, r.mb, true)
	_ = r.b.St.SetBase(r.mb.Key(), "common", s1)
	_ = r.b.St.SetBase(r.mb.Key(), "firefox", f1)
	if _, bm, _ := headManifestOf(t, r); bm["bmShop000001"] == nil {
		t.Skipf("the places fixture did not stage a bookmark: %v", bm)
	}
	// A and B both change k; B's browser is open: B merges and folds
	setK(t, r.ma, "from-A", 100*time.Second)
	if _, err := r.a.pushStaged(r.ctx, r.ma, nil, nil); err != nil {
		t.Fatal(err)
	}
	setK(t, r.mb, "from-B", 200*time.Second)
	release := holdProfileOpen(t, r.mb.Path)
	defer release()
	if res, err := r.b.pushStaged(r.ctx, r.mb, nil, nil); err != nil || res[0].Status != StMerged {
		t.Fatalf("want a merge, got %+v %v", res, err)
	}
	if _, ok := r.b.St.Folded(r.mb.Key(), "common"); !ok {
		t.Fatal("no folded record")
	}
	// the owner deletes the bookmark in the open browser
	writePlaces(t, r.mb, false)
	if out := r.b.syncProfile(r.ctx, r.mb); out.Err != nil {
		t.Fatal(out.Err)
	}
	_, bm, tombs := headManifestOf(t, r)
	if bm["bmShop000001"] != nil || tombs["bmShop000001"] == 0 {
		t.Fatalf("the bookmark deleted after the fold is still on the head: nodes %v tombstones %v", bm, tombs)
	}
}

// SetBase (every push, restore, adoption) clears the folded record, so it is never used against a newer base.
func TestSetBaseClearsTheFoldedRecord(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	if err := r.b.St.SetFolded(r.mb.Key(), "common", state.Folded{Base: "01M0000000000000000000000A", Snapshot: "x", BlobID: "b", Sealed: []byte("s")}); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.b.St.Folded(r.mb.Key(), "common"); !ok {
		t.Fatal("record not stored")
	}
	if err := r.b.St.SetBase(r.mb.Key(), "common", "01M0000000000000000000000B"); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.b.St.Folded(r.mb.Key(), "common"); ok {
		t.Fatal("SetBase left the folded record in place")
	}
}

// Reading the folded record (status --changes does it without the profile lock) never deletes anything; a record that
// belongs to another base is only ignored.
func TestLoadFoldedDoesNotDeleteAStaleRecord(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	setK(t, r.ma, "from-A", 100*time.Second)
	if _, err := r.a.pushStaged(r.ctx, r.ma, nil, nil); err != nil {
		t.Fatal(err)
	}
	setK(t, r.mb, "from-B", 200*time.Second)
	release := holdProfileOpen(t, r.mb.Path)
	defer release()
	if _, err := r.b.pushStaged(r.ctx, r.mb, nil, nil); err != nil {
		t.Fatal(err)
	}
	if man, _ := r.b.loadFolded(r.mb, "common", "01M0000000000000000000000Z"); man != nil {
		t.Fatal("a record made against another base was used")
	}
	if _, ok := r.b.St.Folded(r.mb.Key(), "common"); !ok {
		t.Fatal("loadFolded deleted the record outside the profile lock")
	}
}

// A record file that was copied from another base, layer or profile is recognised by the identity sealed inside it.
func TestFoldedRecordIsBoundToItsBaseLayerAndProfile(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	setK(t, r.ma, "from-A", 100*time.Second)
	if _, err := r.a.pushStaged(r.ctx, r.ma, nil, nil); err != nil {
		t.Fatal(err)
	}
	setK(t, r.mb, "from-B", 200*time.Second)
	release := holdProfileOpen(t, r.mb.Path)
	defer release()
	if _, err := r.b.pushStaged(r.ctx, r.mb, nil, nil); err != nil {
		t.Fatal(err)
	}
	f, ok := r.b.St.Folded(r.mb.Key(), "common")
	if !ok {
		t.Fatal("no record")
	}
	if man, _ := r.b.loadFolded(r.mb, "common", f.Base); man == nil {
		t.Fatal("the record of this base does not load")
	}
	// the same sealed bytes presented as the record of the firefox layer must not load
	if err := r.b.St.SetFolded(r.mb.Key(), "firefox", *f); err != nil {
		t.Fatal(err)
	}
	if man, _ := r.b.loadFolded(r.mb, "firefox", f.Base); man != nil {
		t.Fatal("a record copied from another layer was accepted")
	}
	other := r.mb
	other.LogicalID = "01M99WXRK0000000000000000B"
	if err := r.b.St.SetFolded(other.Key(), "common", *f); err != nil {
		t.Fatal(err)
	}
	if man, _ := r.b.loadFolded(other, "common", f.Base); man != nil {
		t.Fatal("a record copied from another profile was accepted")
	}
}

// Removing a mapping outside sync.go (deleting the profile, a deleted-on-server notice, a failed variant) forgets its
// folded records and change times.
func TestRemovingAMappingForgetsItsFoldedRecords(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	rec := state.Folded{Base: "01M0000000000000000000000A", Snapshot: "x", BlobID: "b", Sealed: []byte("s")}
	if err := r.b.St.SetFolded(r.mb.Key(), "common", rec); err != nil {
		t.Fatal(err)
	}
	if err := r.b.St.SaveConfig(r.b.Cfg); err != nil {
		t.Fatal(err)
	}
	r.b.dropMapping(r.mb.Path)
	if _, ok := r.b.St.Folded(r.mb.Key(), "common"); ok {
		t.Fatal("dropMapping left the folded record behind")
	}
}

// "Use this computer's copy" commits over the head: the conflict lists come from the head, not from this computer's
// older base. Otherwise an entry the owner resolved meanwhile (open in the old base) comes back as open.
func TestUseLocalKeepsResolvedConflictsResolved(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	setK(t, r.ma, "from-A", 100*time.Second)
	if _, err := r.a.pushStaged(r.ctx, r.ma, nil, nil); err != nil {
		t.Fatal(err)
	}
	setK(t, r.mb, "from-B", 200*time.Second)
	// B's browser is closed: it merges, applies the merge and its base is the head that lists the conflict as open
	if res, err := r.b.pushStaged(r.ctx, r.mb, nil, nil); err != nil || res[0].Status != StMerged {
		t.Fatalf("want a merge, got %+v %v", res, err)
	}
	if out := r.b.syncProfile(r.ctx, r.mb); out.Err != nil {
		t.Fatal(out.Err)
	}
	if n := len(r.open(t, r.b)); n != 1 {
		t.Fatalf("want one open conflict, got %d", n)
	}
	r.resolve(t, r.a, "keep_current") // the owner resolves it on A; B has not heard
	if _, err := r.b.UseLocal(r.ctx, "Work"); err != nil {
		t.Fatal(err)
	}
	if n := len(r.open(t, r.a)); n != 0 {
		t.Fatalf("UseLocal brought the resolved conflict back (%d open)", n)
	}
	_, _, man, err := r.b.LoadHeadManifest(r.ctx, r.ma.LogicalID, "common", r.head())
	if err != nil || len(man.Decided) != 1 {
		t.Fatalf("the decision was lost: %v %+v", err, man.Decided)
	}
}
