package snapshot

import (
	"archive/tar"
	"compress/gzip"
	"database/sql"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"foxsync/internal/crypt"
	"foxsync/internal/policy"
)

const (
	blobOrigin = "storage/default/moz-extension+++aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa^userContextId=4294967295"
	blobDB     = blobOrigin + "/idb/1.sqlite"
	blobFiles  = blobOrigin + "/idb/1.files/"
)

// idbProfile is a profile with one add-on whose database lists the file ids of listed (value says what the record is).
func idbProfile(t *testing.T, value string, listed []int, files map[string]string) string {
	t.Helper()
	prof := filepath.Join(t.TempDir(), "p.default")
	wr(t, prof, "prefs.js", `user_pref("extensions.webextensions.uuids", "{\"a@b\":\"aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa\"}");`+"\n", 0o600)
	wr(t, prof, "extensions.json", `{"schemaVersion":37,"addons":[{"id":"a@b","location":"app-profile","defaultLocale":{"name":"Test Add-on"}}]}`, 0o600)
	wr(t, prof, "extensions/a@b.xpi", xpiBytes(t, `{}`), 0o600)
	writeIDB(t, prof, value, listed, 416)
	for n, c := range files {
		wr(t, prof, blobFiles+n, c, 0o644)
	}
	return prof
}

func writeIDB(t *testing.T, prof, value string, listed []int, version int) {
	t.Helper()
	p := filepath.Join(prof, filepath.FromSlash(blobDB))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(p)
	db, err := sql.Open("sqlite", p)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	q := fmt.Sprintf(`PRAGMA user_version=%d;
		CREATE TABLE database(name TEXT PRIMARY KEY, origin TEXT NOT NULL, version INTEGER) WITHOUT ROWID;
		CREATE TABLE object_store(id INTEGER PRIMARY KEY, name TEXT); CREATE TABLE object_store_index(id INTEGER PRIMARY KEY);
		CREATE TABLE object_data(object_store_id INTEGER, key BLOB, index_data_values BLOB, file_ids TEXT, data BLOB);
		CREATE TABLE file(id INTEGER PRIMARY KEY, refcount INTEGER NOT NULL);
		INSERT INTO database VALUES ('v', 'moz-extension://aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa^userContextId=4294967295', 1);`, version)
	for _, id := range listed {
		q += fmt.Sprintf(`INSERT INTO file VALUES (%d, 1); INSERT INTO object_data VALUES (1, %d, NULL, '-%d', x'%x');`, id, id, id, value)
	}
	if _, err := db.Exec(q); err != nil {
		t.Fatal(err)
	}
}

func blobNames(prof string) []string {
	var out []string
	ents, _ := os.ReadDir(filepath.Join(prof, filepath.FromSlash(blobFiles)))
	for _, e := range ents {
		if !e.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out
}

func tarProfile(t *testing.T, prof string) string {
	t.Helper()
	name := filepath.Join(t.TempDir(), "b.tar.gz")
	f, err := os.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz := gzip.NewWriter(f)
	defer gz.Close()
	tw := tar.NewWriter(gz)
	defer tw.Close()
	_ = filepath.WalkDir(prof, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		fi, _ := d.Info()
		h, _ := tar.FileInfoHeader(fi, "")
		rel, _ := filepath.Rel(prof, p)
		h.Name = filepath.ToSlash(rel)
		b, _ := os.ReadFile(p)
		_ = tw.WriteHeader(h)
		_, err = tw.Write(b)
		return err
	})
	return name
}

func TestStrayBlobFilesAreMovedAside(t *testing.T) {
	prof := idbProfile(t, "rec", []int{1}, map[string]string{"1": "one", "2": "two", "journals/7": ""})
	save := filepath.Join(t.TempDir(), "strays")
	r := RepairAddonData(prof, save, nil)
	if r.Moved != 1 || len(r.Lost) != 0 || !slices.Equal(blobNames(prof), []string{"1"}) {
		t.Fatalf("%+v, left %v", r, blobNames(prof))
	}
	moved := filepath.Join(r.SavedIn, filepath.FromSlash(blobFiles), "2")
	fi, err := os.Stat(moved)
	if b, _ := os.ReadFile(moved); err != nil || string(b) != "two" || fi.Mode().Perm() != 0o600 {
		t.Fatalf("moved file: %v %q", err, b)
	}
	if _, err := os.Stat(filepath.Join(prof, filepath.FromSlash(blobFiles), "journals", "7")); err != nil {
		t.Error("journals touched")
	}
	// a schema that is not known: nothing is concluded
	prof = idbProfile(t, "rec", []int{1}, map[string]string{"2": "two"})
	writeIDB(t, prof, "rec", []int{1}, 999*16)
	if r := RepairAddonData(prof, save, nil); r.Moved != 0 || len(blobNames(prof)) != 1 {
		t.Errorf("unknown schema was touched: %+v", r)
	}
}

// Rows that are only in the write-ahead log count.
func TestBlobListIncludesWAL(t *testing.T) {
	prof := idbProfile(t, "rec", []int{1}, map[string]string{"1": "one", "2": "two"})
	db, err := sql.Open("sqlite", filepath.Join(prof, filepath.FromSlash(blobDB)))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; INSERT INTO file VALUES (2, 1)`); err != nil {
		t.Fatal(err)
	}
	if p := InspectAddonData(prof); len(p) != 0 {
		t.Errorf("%+v", p)
	}
}

func TestLostBlobFileComesFromAProvenBackup(t *testing.T) {
	good := tarProfile(t, idbProfile(t, "rec", []int{1}, map[string]string{"1": "one"}))
	otherRecord := tarProfile(t, idbProfile(t, "other", []int{1}, map[string]string{"1": "elsewhere"}))
	otherBytes := tarProfile(t, idbProfile(t, "rec", []int{1}, map[string]string{"1": "uno"}))
	mixed := tarProfile(t, idbProfile(t, "rec", []int{1}, map[string]string{"1": "uno", "2": "x"}))
	for name, c := range map[string]struct {
		backups []string
		want    string
	}{
		"proven":             {[]string{otherRecord, mixed, good}, "one"},
		"different database": {[]string{otherRecord}, ""},
		"mixed backup":       {[]string{mixed}, ""},
		"backups disagree":   {[]string{good, otherBytes}, ""},
	} {
		prof := idbProfile(t, "rec", []int{1}, nil)
		r := RepairAddonData(prof, t.TempDir(), c.backups)
		b, _ := os.ReadFile(filepath.Join(prof, filepath.FromSlash(blobFiles), "1"))
		if string(b) != c.want || (c.want == "") != (len(r.Lost) == 1) {
			t.Errorf("%s: %q, %+v", name, b, r)
		}
	}
}

// A mix is never uploaded: strays are left out, and a database with a lost file keeps the base's version as a whole. An
// old snapshot that holds a mix does not write it over a database that fits its files.
func TestBrokenUnitsAreNeitherUploadedNorApplied(t *testing.T) {
	pol := policy.Embedded()
	keys, _ := crypt.DeriveKeys(crypt.MasterKey{1, 2, 3})
	blobs := map[string][]byte{}
	layer := func(prof string, base *Manifest) *Manifest {
		st, err := StageWith(prof, t.TempDir(), pol, StageOpts{})
		if err != nil {
			t.Fatal(err)
		}
		defer st.Cleanup()
		m, refs, err := BuildLayer(st, "common", policy.Common, keys)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range refs {
			blobs[r.ID], _ = r.Read()
		}
		st.CarryDeferred(m, base, policy.Common)
		return m
	}
	const db, f1, f2 = "^userContextId=4294967295|idb/1.sqlite", "^userContextId=4294967295|idb/1.files/1", "^userContextId=4294967295|idb/1.files/2"
	has := func(m *Manifest, k string) bool { _, ok := m.Extensions["a@b"].Storage[k]; return ok }

	good := layer(idbProfile(t, "good", []int{1}, map[string]string{"1": "one"}), nil)
	if m := layer(idbProfile(t, "rec", []int{1}, map[string]string{"1": "one", "2": "stray"}), nil); !has(m, f1) || has(m, f2) {
		t.Errorf("stray uploaded: %v", m.Extensions["a@b"].Storage)
	}
	broken := layer(idbProfile(t, "bad", []int{2}, map[string]string{"1": "one"}), good)
	if got, want := broken.Extensions["a@b"].Storage, good.Extensions["a@b"].Storage; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("broken unit: %v, want the base's", got)
	}
	if m := layer(idbProfile(t, "bad", []int{2}, nil), nil); has(m, db) {
		t.Error("broken unit uploaded without a base")
	}

	// the snapshot an old version made: database from one computer, files from another
	mix := layer(idbProfile(t, "mix", []int{1}, map[string]string{"1": "one"}), nil)
	mix.Extensions["a@b"].Storage[db] = broken.Extensions["a@b"].Storage[db]
	mix.Extensions["a@b"].Storage[db] = layer(idbProfile(t, "new", []int{2}, map[string]string{"2": "two"}), nil).Extensions["a@b"].Storage[db]
	blob := func(id string) ([]byte, error) { return blobs[id], nil }
	apply := func(prof string) {
		if _, err := Materialise(ApplyInput{ProfileDir: prof, Pol: pol, Layers: map[string]*Manifest{policy.Common: mix}, Blob: blob}); err != nil {
			t.Fatal(err)
		}
	}
	local := idbProfile(t, "mine", []int{3}, map[string]string{"3": "three"})
	apply(local)
	if p := InspectAddonData(local); len(p) != 0 || !slices.Equal(blobNames(local), []string{"3"}) {
		t.Errorf("mix written over a good database: %+v %v", p, blobNames(local))
	}
	empty := idbProfile(t, "mine", nil, nil)
	apply(empty)
	if got := blobNames(empty); len(got) != 0 { // nothing better here: the database, without the file that is not its
		t.Errorf("stray written: %v", got)
	}
	// a broken database that exists only here stays
	only := idbProfile(t, "only", []int{5}, map[string]string{"6": "six"})
	mix = layer(idbProfile(t, "x", nil, nil), nil)
	delete(mix.Extensions["a@b"].Storage, db)
	mix.Extensions["a@b"].Storage["^userContextId=4294967295|ls/data.sqlite"] = good.Extensions["a@b"].Storage[f1]
	apply(only)
	if _, err := os.Stat(filepath.Join(only, filepath.FromSlash(blobDB))); err != nil {
		t.Error("a broken database that only this computer has was removed")
	}
}
