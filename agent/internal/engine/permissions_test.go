package engine

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"foxsync/internal/state"
)

const testUUIDA, testUUIDB = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"

// permDB runs statements on a computer's permissions.sqlite, making it first, and closes it again: Windows does not
// let foxsync replace a file that is open.
func permDB(t *testing.T, m state.Mapping, stmts ...string) {
	t.Helper()
	withPermDB(t, m, func(*sql.DB) {}, stmts...)
}

func withPermDB(t *testing.T, m state.Mapping, use func(*sql.DB), stmts ...string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(m.Path, "permissions.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, s := range append([]string{
		`CREATE TABLE IF NOT EXISTS moz_perms (id INTEGER PRIMARY KEY,origin TEXT,type TEXT,permission INTEGER,expireType INTEGER,expireTime INTEGER,modificationTime INTEGER)`,
		`PRAGMA user_version=13`}, stmts...) {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	use(db)
}

// permScan reads the one value of a query.
func permScan(t *testing.T, m state.Mapping, q string, to any) error {
	t.Helper()
	var err error
	withPermDB(t, m, func(db *sql.DB) { err = db.QueryRow(q).Scan(to) })
	return err
}

func perm(origin, typ, val, expire, at string) string {
	return `INSERT INTO moz_perms (origin,type,permission,expireType,expireTime,modificationTime) VALUES ('` + origin + `','` + typ + `',` + val + `,` + expire + `,0,` + at + `)`
}

func perms(t *testing.T, m state.Mapping) string {
	t.Helper()
	var s string
	if err := permScan(t, m, `SELECT group_concat(x, ' ') FROM (SELECT origin||'/'||type||'='||permission x FROM moz_perms ORDER BY 1)`, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

// Each computer has rows of its own (its add-on ids, session permissions): no conflict, nothing travels, nothing is
// lost. Different sites combine; one site permission changed on both is decided by the newest change.
func TestPermissionsMergeRowByRow(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	permDB(t, r.ma, perm("https://a.example", "geo", "1", "0", "100"), perm("moz-extension://"+testUUIDA, "storage", "1", "0", "100"))
	joined(t, r) // B takes A's
	permDB(t, r.mb, `DELETE FROM moz_perms`, perm("https://a.example", "geo", "1", "0", "100"), perm("moz-extension://"+testUUIDB, "storage", "1", "0", "200"), perm("https://s.example", "popup", "1", "2", "200"))
	permDB(t, r.ma, perm("moz-extension://"+testUUIDA, "idb", "1", "0", "300"))
	syncBoth(t, r)
	syncBoth(t, r)
	if cv := r.open(t, r.a); len(cv) != 0 {
		t.Fatalf("conflict without a change by a person: %+v", cv)
	}
	permDB(t, r.ma, perm("https://b.example^userContextId=2", "camera", "1", "0", "400"), `UPDATE moz_perms SET permission=2, modificationTime=500 WHERE origin='https://a.example'`)
	permDB(t, r.mb, perm("https://c.example", "camera", "1", "0", "450"), `UPDATE moz_perms SET permission=3, modificationTime=600 WHERE origin='https://a.example'`)
	syncBoth(t, r)
	syncBoth(t, r)
	const sites = "https://a.example/geo=3 https://b.example^userContextId=2/camera=1 https://c.example/camera=1"
	wantA := sites + " moz-extension://" + testUUIDA + "/idb=1 moz-extension://" + testUUIDA + "/storage=1"
	wantB := sites + " https://s.example/popup=1 moz-extension://" + testUUIDB + "/storage=1"
	if a, b := perms(t, r.ma), perms(t, r.mb); a != wantA || b != wantB {
		t.Fatalf("\nA %s\nwant %s\nB %s\nwant %s", a, wantA, b, wantB)
	}
	cv := r.open(t, r.a)
	for _, c := range cv {
		if !c.Auto {
			t.Fatalf("needs the owner: %+v", c)
		}
	}
}

const visits = `CREATE TABLE IF NOT EXISTS moz_origin_interactions (origin TEXT PRIMARY KEY,lastInteractionTime INTEGER)`

// Visit times and dates alone are no change: no commit.
func TestPermissionTimesMakeNoCommit(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	permDB(t, r.ma, visits, perm("https://a.example", "geo", "1", "0", "100"), `INSERT INTO moz_origin_interactions VALUES('https://a.example',1)`)
	joined(t, r)
	head := nativeHead(r)
	for i := range 3 {
		permDB(t, r.ma, visits, fmt.Sprintf(`UPDATE moz_perms SET modificationTime=%d`, 500+i), fmt.Sprintf(`INSERT OR REPLACE INTO moz_origin_interactions VALUES('https://a.example',%d)`, 1000+i))
		permDB(t, r.mb, visits, fmt.Sprintf(`INSERT OR REPLACE INTO moz_origin_interactions VALUES('https://a.example',%d)`, 2000+i))
		syncBoth(t, r)
	}
	if nativeHead(r) != head {
		t.Fatal("committed")
	}
}

// Firefox turns a permanent block into the timed allow given over it. That is no removal, and the allow does not come
// back over a block.
func TestTimedRowNeverBeatsABlock(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	permDB(t, r.ma, perm("https://a.example", "camera", "2", "0", "100"), perm("https://z.example", "geo", "1", "0", "100"))
	joined(t, r)
	const both = "https://a.example/camera=2 https://z.example/geo=1"
	permDB(t, r.ma, `UPDATE moz_perms SET permission=1,expireType=2,expireTime=99999999999999,modificationTime=500 WHERE type='camera'`)
	permDB(t, r.ma, perm("https://n.example", "geo", "1", "0", "600")) // something to commit
	syncBoth(t, r)
	syncBoth(t, r)
	if got := perms(t, r.mb); got != "https://a.example/camera=2 https://n.example/geo=1 https://z.example/geo=1" {
		t.Fatal("the block went from the other computer:", got)
	}
	permDB(t, r.mb, perm("https://m.example", "geo", "1", "0", "700"))
	syncBoth(t, r)
	syncBoth(t, r)
	var n int
	if err := permScan(t, r.ma, `SELECT count(*) FROM moz_perms WHERE type='camera'`, &n); err != nil || n != 1 {
		t.Fatalf("A has %d camera rows (%v): %s (%s)", n, err, perms(t, r.ma), both)
	}
}

// A clock that is ahead does not win for ever.
func TestPermissionTimesAreClamped(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	permDB(t, r.ma, perm("https://a.example", "camera", "3", "0", "100"))
	joined(t, r)
	permDB(t, r.ma, fmt.Sprintf(`UPDATE moz_perms SET permission=1,modificationTime=%d`, time.Now().UnixMilli()+86400000*3650))
	syncOne(t, r, r.a, r.ma)
	permDB(t, r.mb, fmt.Sprintf(`UPDATE moz_perms SET permission=2,modificationTime=%d`, time.Now().UnixMilli()+1500))
	syncBoth(t, r)
	syncBoth(t, r)
	for _, m := range []state.Mapping{r.ma, r.mb} {
		if got := perms(t, m); got != "https://a.example/camera=2" {
			t.Fatal(got)
		}
	}
}

// "Use other side" changes the permission in question and no other site.
func TestSwapPermissionLeavesOtherSites(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	permDB(t, r.ma, perm("https://a.example", "camera", "2", "0", "100"))
	joined(t, r)
	permDB(t, r.mb, `UPDATE moz_perms SET permission=3,modificationTime=200`, perm("https://onlyB.example", "camera", "2", "0", "200"))
	permDB(t, r.ma, `UPDATE moz_perms SET permission=1,modificationTime=300`, perm("https://onlyA.example", "camera", "2", "0", "300"))
	syncBoth(t, r)
	syncBoth(t, r)
	cv := r.open(t, r.b)
	if len(cv) != 1 {
		t.Fatalf("setup: %+v", cv)
	}
	before := perms(t, r.mb)
	if _, err := r.b.ResolveConflicts(r.ctx, r.ma.LogicalID, "firefox", nativeHead(r), map[string]string{cv[0].ID: "keep_other"}); err != nil {
		t.Fatal(err)
	}
	const others = " https://onlyA.example/camera=2 https://onlyB.example/camera=2"
	after := perms(t, r.mb)
	if after == before || after != "https://a.example/camera=1"+others && after != "https://a.example/camera=3"+others {
		t.Fatalf("before %s\nafter %s", before, after)
	}
}

// Firefox replaces a damaged permissions.sqlite by an empty one: that removes nobody's blocks.
func TestEmptiedPermissionsKeepTheOthers(t *testing.T) {
	t.Parallel()
	for _, both := range []bool{false, true} {
		t.Run(fmt.Sprint("merge=", both), func(t *testing.T) {
			r := newStickRig(t)
			var rows []string
			for _, s := range []string{"a", "b", "c", "d"} {
				rows = append(rows, perm("https://"+s+".example", "camera", "2", "0", "100"))
			}
			permDB(t, r.ma, rows...)
			joined(t, r)
			if err := os.Remove(filepath.Join(r.mb.Path, "permissions.sqlite")); err != nil {
				t.Fatal(err)
			}
			permDB(t, r.mb)
			if both {
				permDB(t, r.ma, perm("https://e.example", "camera", "2", "0", "200"))
			}
			syncBoth(t, r)
			syncBoth(t, r)
			var n int
			if err := permScan(t, r.ma, `SELECT count(*) FROM moz_perms`, &n); err != nil || n < 4 {
				t.Fatalf("A keeps %d blocks (%v)", n, err)
			}
		})
	}
}

// The fingerprint taken after an apply must be the one the next push computes. When only the push replaced equal
// permissions by the base's file, any other file that differs in bytes alone was uploaded, by each computer in turn.
func TestFingerprintIsWhatAPushCompares(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	permDB(t, r.ma, perm("https://a.example", "geo", "1", "0", "100"))
	permDB(t, r.mb, visits, `INSERT INTO moz_origin_interactions VALUES('https://b.example',7)`)
	joined(t, r)
	permDB(t, r.ma, perm("https://c.example", "geo", "1", "0", "300"))
	syncBoth(t, r) // B applies: its file keeps a table A's does not have, so the same permissions are other bytes
	st, err := r.b.stage(r.mb, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Cleanup()
	for _, l := range layersOf(r.mb) {
		base, _ := r.b.St.Base(r.mb.Key(), l.Name)
		sid, sum, err := r.b.St.Applied(r.mb.Key(), l.Name)
		if err != nil || sid != base || sum == "" {
			t.Fatalf("%s: fingerprint of %q, base %q: %v", l.Name, sid, base, err)
		}
		man, _, _, err := r.b.localDiff(r.ctx, r.mb, st, l, base)
		if err != nil {
			t.Fatal(err)
		}
		if raw, _ := man.Marshal(); manifestSum(raw) != sum {
			t.Errorf("%s: a push would not recognise what was just applied", l.Name)
		}
	}
}
