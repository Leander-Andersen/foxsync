package engine

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klauspost/compress/snappy"
)

// saveValue writes the add-on database of the rig as Firefox does: layout 27 with value version 9 (161 and later), or
// 26 with version 0.
func (r addonRig) saveValue(dev, val string, version byte) {
	p := r.path(dev, r.db(dev))
	_ = os.Remove(p)
	db, err := sql.Open("sqlite", p)
	if err != nil {
		r.t.Fatal(err)
	}
	defer db.Close()
	uv := "416"
	if version != 0 {
		uv = "432"
	}
	data := snappy.Encode(nil, append([]byte{3, 0, version, 0, 0, 0, 0xf1, 0xff}, val...))
	if _, err := db.Exec(`CREATE TABLE object_data(object_store_id INTEGER, key TEXT, file_ids TEXT, data BLOB, PRIMARY KEY(object_store_id, key)) WITHOUT ROWID;
		CREATE TABLE file(id INTEGER PRIMARY KEY, refcount INTEGER NOT NULL); PRAGMA user_version=` + uv); err != nil {
		r.t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO object_data VALUES (1, 'k', NULL, ?)`, data); err != nil {
		r.t.Fatal(err)
	}
}

// value is what the database holds: layout, value version and text.
func (r addonRig) value(dev string) (layout int, version byte, val string) {
	db, _ := sql.Open("sqlite", r.path(dev, r.db(dev)))
	defer db.Close()
	var data []byte
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&layout); err != nil {
		r.t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT data FROM object_data`).Scan(&data); err != nil {
		r.t.Fatal(err)
	}
	plain, err := snappy.Decode(nil, data)
	if err != nil {
		r.t.Fatal(err)
	}
	return layout >> 4, plain[2], string(plain[8:])
}

// open is what Firefox 161 and later does to a database in the older layout.
func (r addonRig) open(dev string) {
	db, _ := sql.Open("sqlite", r.path(dev, r.db(dev)))
	defer db.Close()
	if _, err := db.Exec(`PRAGMA user_version=432`); err != nil {
		r.t.Fatal(err)
	}
}

func (r addonRig) idle(dev string) {
	e, m := r.a, r.ma
	if dev == "B" {
		e, m = r.b, r.mb
	}
	o := e.SyncProfile(r.ctx, m)
	changed := o.Applied != nil
	for _, p := range o.Pushed {
		changed = changed || p.Status != StUnchanged
	}
	if o.Err != nil || o.Conflict != nil || changed {
		r.t.Fatalf("%s had a change to sync: %+v %+v %v %v", dev, o.Pushed, o.Applied, o.Conflict, o.Err)
	}
}

// What a new Firefox wrote reaches the other computer in the older form, and neither has anything to sync afterwards,
// also when the new one opens its database again. "as is": the upload came from an agent that did not translate.
func TestNewerDatabaseFormat(t *testing.T) {
	for _, asIs := range []bool{false, true} {
		name := map[bool]string{false: "translated", true: "as is"}[asIs]
		t.Run(name, func(t *testing.T) {
			r := newAddonRig(t)
			_ = os.RemoveAll(filepath.Join(filepath.Dir(r.path("A", r.db("A"))), "1.files"))
			if asIs {
				t.Setenv("FOXSYNC_TEST", "1")
				t.Setenv("FOXSYNC_TEST_IDB_AS_IS", "1")
			}
			r.saveValue("A", "from the new browser", 9)
			r.sync("A")
			t.Setenv("FOXSYNC_TEST_IDB_AS_IS", "")
			r.sync("B")
			if l, v, val := r.value("B"); l != 26 || v != 0 || val != "from the new browser" {
				t.Fatal(l, v, val)
			}
			r.idle("B")
			r.sync("A") // nothing to decide
			r.open("B")
			r.idle("B")
			r.idle("A")
			r.saveValue("B", "from the old browser", 0)
			r.sync("B")
			r.sync("A")
			if _, _, val := r.value("A"); val != "from the old browser" {
				t.Fatal(val)
			}
			r.idle("A")
		})
	}
}

// A database in a form this computer's browser may not read is kept as it is, not pushed over the newer one, and
// written once the browser was updated.
func TestUnknownDatabaseFormatWaits(t *testing.T) {
	r := newAddonRig(t)
	_ = os.RemoveAll(filepath.Join(filepath.Dir(r.path("A", r.db("A"))), "1.files"))
	r.saveValue("A", "old", 0)
	r.sync("A")
	r.sync("B")
	r.saveValue("A", "future", 10)
	r.sync("A")
	o := r.b.SyncProfile(r.ctx, r.mb)
	if o.Err != nil || o.Conflict != nil || o.Applied == nil || o.Applied.Apply == nil {
		t.Fatal(o.Err, o.Conflict, o.Applied)
	}
	warned := 0
	for _, w := range o.Applied.Apply.Warnings {
		if strings.Contains(w, "newer browser") && strings.Contains(w, addonID) {
			warned++
		}
	}
	if _, _, val := r.value("B"); val != "old" || warned != 1 {
		t.Fatal(val, o.Applied.Apply.Warnings)
	}
	r.changeOnB()
	r.sync("A")
	if _, v, val := r.value("A"); val != "future" || v != 10 {
		t.Fatal("B pushed its own over the newer one:", v, val)
	}
	// the updated browser has written a database of its own in the new form
	other := filepath.Join(r.mb.Path, "storage", "permanent", "chrome", "idb", "x.sqlite")
	if err := os.MkdirAll(filepath.Dir(other), 0o700); err != nil {
		t.Fatal(err)
	}
	db, _ := sql.Open("sqlite", other)
	if _, err := db.Exec(`CREATE TABLE object_data(object_store_id INTEGER, key TEXT, file_ids TEXT, data BLOB); PRAGMA user_version=432`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO object_data VALUES (1,'k',NULL,?)`, snappy.Encode(nil, []byte{3, 0, 10, 0, 0, 0, 0xf1, 0xff})); err != nil {
		t.Fatal(err)
	}
	db.Close()
	r.sync("B")
	r.sync("B")
	if _, _, val := r.value("B"); val != "future" {
		t.Fatal(val)
	}
}
