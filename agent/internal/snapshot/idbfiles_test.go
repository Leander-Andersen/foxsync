package snapshot

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

const (
	blobOrigin = "storage/default/moz-extension+++aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa^userContextId=4294967295"
	blobDB     = blobOrigin + "/idb/1.sqlite"
	blobFiles  = blobOrigin + "/idb/1.files/"
)

// idbProfile is a profile with one add-on whose database lists the file ids of listed.
func idbProfile(t *testing.T, listed []int, files map[string]string) string {
	t.Helper()
	prof := filepath.Join(t.TempDir(), "p.default")
	wr(t, prof, "prefs.js", `user_pref("extensions.webextensions.uuids", "{\"a@b\":\"aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa\"}");`+"\n", 0o600)
	wr(t, prof, "extensions.json", `{"schemaVersion":37,"addons":[{"id":"a@b","location":"app-profile"}]}`, 0o600)
	wr(t, prof, "extensions/a@b.xpi", xpiBytes(t, `{}`), 0o600)
	for n, c := range files {
		wr(t, prof, blobFiles+n, c, 0o644)
	}
	p := filepath.Join(prof, filepath.FromSlash(blobDB))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", p)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	q := `PRAGMA user_version=416; CREATE TABLE database(name TEXT PRIMARY KEY, origin TEXT NOT NULL); CREATE TABLE file(id INTEGER PRIMARY KEY, refcount INTEGER NOT NULL);`
	for _, id := range listed {
		q += fmt.Sprintf(`INSERT INTO file VALUES (%d, 1);`, id)
	}
	if _, err := db.Exec(q); err != nil {
		t.Fatal(err)
	}
	return prof
}

// What only the write-ahead log holds counts: a database with one is judged like any other.
func TestInspectReadsTheWAL(t *testing.T) {
	prof := idbProfile(t, []int{1}, map[string]string{"1": "one", "2": "two", "3": "pending", "journals/3": ""})
	db, err := sql.Open("sqlite", filepath.Join(prof, filepath.FromSlash(blobDB)))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; INSERT INTO file VALUES (4, 1)`); err != nil {
		t.Fatal(err)
	}
	p := InspectAddonData(prof)
	if len(p) != 1 || !slices.Equal(p[0].Stray, []string{"2"}) || !slices.Equal(p[0].Missing, []string{"4"}) {
		t.Fatalf("%+v", p)
	}
}
