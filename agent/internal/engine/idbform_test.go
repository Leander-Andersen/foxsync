package engine

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// layoutOnServer is the layout of A's add-on database in the current snapshot.
func (r addonRig) layoutOnServer() int {
	r.t.Helper()
	_, _, man, err := r.a.LoadHeadManifest(r.ctx, r.ma.LogicalID, "common", r.head())
	if err != nil {
		r.t.Fatal(err)
	}
	f, err := r.a.idbFormat(r.ctx, "|idb/1", unitOfMan(man, addonID, "|idb/1"))
	if err != nil {
		r.t.Fatal(err)
	}
	return f.Layout
}

// A snapshot an older agent made holds the newer format. That alone uploads nothing; the next push that happens anyway
// sends the older form, so that agents that do not translate can read it (DESIGN section 77).
func TestAPushSendsTheOlderFormOfAnUnchangedDatabase(t *testing.T) {
	r := newAddonRig(t)
	if err := os.RemoveAll(filepath.Join(filepath.Dir(r.path("A", r.db("A"))), "1.files")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FOXSYNC_TEST", "1")
	t.Setenv("FOXSYNC_TEST_IDB_AS_IS", "1")
	r.saveValue("A", "from the new browser", 9)
	r.sync("A")
	t.Setenv("FOXSYNC_TEST_IDB_AS_IS", "")
	commits := r.ms.n
	r.idle("A")
	if r.ms.n != commits || r.layoutOnServer() != 27 {
		t.Fatal("set-up, or an upload only because of the form")
	}
	prefs := r.path("A", "prefs.js")
	b, _ := os.ReadFile(prefs)
	if err := os.WriteFile(prefs, append(b, []byte("user_pref(\"another\", 1);\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	r.sync("A")
	if got := r.layoutOnServer(); got != 26 {
		t.Fatal("the snapshot still has layout", got)
	}
	r.idle("A")
}

func TestLargeFilesAreComparedInPieces(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	data := make([]byte, 16<<20)
	for _, p := range []string{a, b} {
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	same := sameContent(a, b)
	runtime.ReadMemStats(&after)
	if used := after.TotalAlloc - before.TotalAlloc; !same || used > 4<<20 {
		t.Fatalf("same %v, %d bytes allocated", same, used)
	}
	data[len(data)-1] = 1
	if err := os.WriteFile(b, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if sameContent(a, b) || sameContent(a, filepath.Join(dir, "none")) {
		t.Fatal("different files count as the same")
	}
}
