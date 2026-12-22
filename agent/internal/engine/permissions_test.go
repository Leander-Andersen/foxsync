package engine

import (
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"

	"foxsync/internal/state"
)

const testUUIDA, testUUIDB = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"

// permDB runs statements on a computer's permissions.sqlite, making it first.
func permDB(t *testing.T, m state.Mapping, stmts ...string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(m.Path, "permissions.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	for _, s := range append([]string{
		`CREATE TABLE IF NOT EXISTS moz_perms (id INTEGER PRIMARY KEY,origin TEXT,type TEXT,permission INTEGER,expireType INTEGER,expireTime INTEGER,modificationTime INTEGER)`,
		`PRAGMA user_version=13`}, stmts...) {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func perm(origin, typ, val, expire, at string) string {
	return `INSERT INTO moz_perms (origin,type,permission,expireType,expireTime,modificationTime) VALUES ('` + origin + `','` + typ + `',` + val + `,` + expire + `,0,` + at + `)`
}

func perms(t *testing.T, m state.Mapping) string {
	t.Helper()
	var s string
	if err := permDB(t, m).QueryRow(`SELECT group_concat(x, ' ') FROM (SELECT origin||'/'||type||'='||permission x FROM moz_perms ORDER BY 1)`).Scan(&s); err != nil {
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
	syncBoth(t, r) // B takes A's
	syncBoth(t, r)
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
