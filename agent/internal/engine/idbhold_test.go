package engine

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klauspost/compress/snappy"

	"foxsync/internal/state"
)

// heldRig: B holds A's database, which is in a form B's browser does not know; B still has "old".
func heldRig(t *testing.T) addonRig {
	t.Helper()
	r := newAddonRig(t)
	if err := os.RemoveAll(filepath.Join(filepath.Dir(r.path("A", r.db("A"))), "1.files")); err != nil {
		t.Fatal(err)
	}
	r.saveValue("A", "old", 0)
	r.sync("A")
	r.sync("B")
	r.saveValue("A", "future", 10)
	r.sync("A")
	r.sync("B")
	if _, _, val := r.value("B"); val != "old" {
		t.Fatal("set-up:", val)
	}
	return r
}

// update stands for B's browser after an update: it has written a database of its own in the new form.
func (r addonRig) update() {
	p := filepath.Join(r.mb.Path, "storage", "permanent", "chrome", "idb", "x.sqlite")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		r.t.Fatal(err)
	}
	db, err := sql.Open("sqlite", p)
	if err != nil {
		r.t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE object_data(object_store_id INTEGER, key TEXT, file_ids TEXT, data BLOB); PRAGMA user_version=432`); err != nil {
		r.t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO object_data VALUES (1,'k',NULL,?)`, snappy.Encode(nil, []byte{3, 0, 10, 0, 0, 0, 0xf1, 0xff})); err != nil {
		r.t.Fatal(err)
	}
}

// quiet: a round without a change does nothing at all.
func (r addonRig) quiet() {
	r.t.Helper()
	commits, bk, said := r.ms.n, len(backupNames(r.t, r.b)), r.warnings()
	r.idle("B")
	if r.ms.n != commits || len(backupNames(r.t, r.b)) != bk || r.warnings() != said {
		r.t.Fatalf("B was not quiet: commits %d, backups %d, said %q", r.ms.n-commits, len(backupNames(r.t, r.b))-bk, strings.TrimPrefix(r.warnings(), said))
	}
}

func (r addonRig) warnings() string {
	if s, ok := r.b.Err.(interface{ String() string }); ok {
		// the shortcut of a quiet round says so in tests
		return strings.ReplaceAll(s.String(), "file index: nothing changed (stat check), staging skipped\n", "")
	}
	return ""
}

func TestHeldDatabaseIsQuiet(t *testing.T) {
	t.Parallel()
	r := heldRig(t)
	for range 3 {
		r.quiet()
	}
}

// What B's add-on saves while its database is held is not sent over the synced data. When B can read that, it becomes
// one listed conflict, with the synced data in use.
func TestSavedWhileHeldBecomesAConflictAtTheRelease(t *testing.T) {
	t.Parallel()
	r := heldRig(t)
	r.saveValue("B", "saved on B", 0)
	r.sync("B")
	r.sync("A")
	if _, _, val := r.value("A"); val != "future" || len(r.stickRig.open(t, r.a)) != 0 {
		t.Fatalf("A holds %q with %d conflicts: B sent its own over the newer one", val, len(r.stickRig.open(t, r.a)))
	}
	r.quiet()
	r.changeOnB() // something else goes up, the held database stays out of it
	r.sync("A")
	if _, _, val := r.value("A"); val != "future" {
		t.Fatal("A holds", val)
	}
	r.update()
	r.sync("B")
	r.sync("B")
	r.sync("A")
	for _, dev := range []string{"A", "B"} {
		if _, _, val := r.value(dev); val != "future" {
			t.Errorf("%s holds %q", dev, val)
		}
	}
	cv := r.stickRig.open(t, r.a)
	if len(cv) != 1 || !strings.HasSuffix(cv[0].Key, "idb/1.sqlite") {
		t.Fatalf("want one conflict for the database, got %+v", cv)
	}
	r.quiet()
	if _, err := r.a.ResolveConflicts(r.ctx, r.ma.LogicalID, "common", cv[0].Snapshot, map[string]string{cv[0].ID: "keep_other"}); err != nil {
		t.Fatal(err)
	}
	if _, _, val := r.value("A"); val != "saved on B" {
		t.Error("the other side is not what B saved:", val)
	}
}

func TestHeldAndUnchangedIsReleasedWithoutAConflict(t *testing.T) {
	t.Parallel()
	r := heldRig(t)
	r.changeOnB()
	r.update()
	r.sync("B")
	r.sync("B")
	if _, _, val := r.value("B"); val != "future" || len(r.stickRig.open(t, r.b)) != 0 {
		t.Fatal(val, r.stickRig.open(t, r.b))
	}
	r.quiet()
}

// A computer that joins while the synced database is one it cannot read: the add-on there makes its first defaults,
// which never replace the synced data.
func TestFreshDefaultsAfterAJoinDoNotReplaceAHeldDatabase(t *testing.T) {
	t.Parallel()
	r := newAddonRig(t)
	if err := os.RemoveAll(filepath.Join(filepath.Dir(r.path("A", r.db("A"))), "1.files")); err != nil {
		t.Fatal(err)
	}
	r.saveValue("A", "future", 10)
	r.sync("A")
	if err := os.RemoveAll(filepath.Join(r.mb.Path, "storage")); err != nil {
		t.Fatal(err)
	}
	if err := r.b.St.SetBase(r.mb.Key(), "common", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := r.b.FirstTransfer(r.ctx, r.mb, state.TransferMerge); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(r.path("B", r.db("B"))), 0o700); err != nil {
		t.Fatal(err)
	}
	r.saveValue("B", "defaults", 0)
	r.sync("B")
	r.sync("A")
	if _, _, val := r.value("A"); val != "future" {
		t.Fatalf("A holds %q", val)
	}
	r.quiet()
	r.update()
	r.sync("B")
	r.sync("B")
	r.sync("A")
	for _, dev := range []string{"A", "B"} {
		if _, _, val := r.value(dev); val != "future" {
			t.Errorf("%s holds %q", dev, val)
		}
	}
	if cv := r.stickRig.open(t, r.a); len(cv) != 1 {
		t.Errorf("want the defaults listed once, got %+v", cv)
	}
}

// A database that cannot be translated is left out of the snapshot with a warning; the rest of the profile syncs.
func TestADatabaseThatCannotBeTranslatedDoesNotStopTheSync(t *testing.T) {
	t.Parallel()
	r := newAddonRig(t)
	if err := os.RemoveAll(filepath.Join(filepath.Dir(r.path("A", r.db("A"))), "1.files")); err != nil {
		t.Fatal(err)
	}
	r.saveValue("A", "old", 0)
	r.sync("A")
	r.sync("B")
	r.saveValue("A", "unusable", 9)
	db, err := sql.Open("sqlite", r.path("A", r.db("A")))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TRIGGER t1 AFTER UPDATE ON object_data BEGIN SELECT no_such_function(); END`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	b, _ := os.ReadFile(r.path("A", "prefs.js"))
	if err := os.WriteFile(r.path("A", "prefs.js"), append(b, []byte("user_pref(\"another\", 1);\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	r.sync("A")
	r.sync("B")
	if _, _, val := r.value("B"); val != "old" || !strings.Contains(prefsText(t, r.mb), "another") {
		t.Fatal(val, prefsText(t, r.mb))
	}
}

// What a restore that was cut off left behind is removed by the next sync.
func TestLeftoverFoldersOfARestoreAreRemoved(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	left := filepath.Join(r.ma.Path, ".foxsync-tmp-123")
	if err := os.MkdirAll(left, 0o700); err != nil {
		t.Fatal(err)
	}
	putFile(t, r.ma, ".foxsync-tmp-123/0", "half written")
	syncOne(t, r, r.a, r.ma)
	if _, err := os.Stat(left); !os.IsNotExist(err) {
		t.Fatal("still there", err)
	}
}
