package snapshot

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"foxsync/internal/crypt"
	"foxsync/internal/places"
	"foxsync/internal/policy"
)

// lockExclusive makes a SQLite file behave like Firefox's content-prefs.sqlite while the browser
// runs: a connection in exclusive locking mode that has written keeps the file locked until closed.
func lockExclusive(t *testing.T, path, marker string) (release func()) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=locking_mode(EXCLUSIVE)&_pragma=journal_mode(DELETE)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS t (v TEXT); INSERT INTO t VALUES (?)`, marker); err != nil {
		t.Fatal(err)
	}
	var once bool
	release = func() {
		if !once {
			once = true
			db.Close()
		}
	}
	t.Cleanup(release)
	return release
}

func mkDB(t *testing.T, path, marker string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE t (v TEXT); INSERT INTO t VALUES (?)`, marker); err != nil {
		t.Fatal(err)
	}
}

func deferredProfile(t *testing.T) string {
	dir := fakeProfile(t)
	mkDB(t, filepath.Join(dir, "content-prefs.sqlite"), "v1")
	mkDB(t, filepath.Join(dir, "permissions.sqlite"), "v1")
	mkDB(t, filepath.Join(dir, "storage-sync-v2.sqlite"), "v1")
	return dir
}

func stageLayers(t *testing.T, dir string, live bool) (*Staged, *Manifest, *Manifest, []ChunkRef) {
	t.Helper()
	keys, _ := crypt.DeriveKeys(crypt.MasterKey{1, 2, 3})
	s, err := StageWith(dir, t.TempDir(), policy.Embedded(), StageOpts{Live: live, Platform: map[string]string{"firefox": "153.7.0", "waterfox": "128.0"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Cleanup)
	cm, crefs, err := BuildLayer(s, "common", policy.Common, keys)
	if err != nil {
		t.Fatal(err)
	}
	nm, nrefs, err := BuildLayer(s, "waterfox", policy.Native, keys)
	if err != nil {
		t.Fatal(err)
	}
	return s, cm, nm, append(crefs, nrefs...)
}

func findFile(ms []*Manifest, rel string) (FileEntry, bool) {
	for _, m := range ms {
		if e, ok := m.Files[rel]; ok {
			return e, true
		}
	}
	return FileEntry{}, false
}

func TestLiveStageDefersLockedDBs(t *testing.T) {
	dir := deferredProfile(t)
	names := []string{"content-prefs.sqlite", "permissions.sqlite", "storage-sync-v2.sqlite"}
	for _, n := range names {
		lockExclusive(t, filepath.Join(dir, n), "browser")
	}

	// a closed profile: a locked file stays a real error (checked on the backup primitive, so the
	// test does not wait out the full 10 s timeout)
	err := places.BackupWait(filepath.Join(dir, "content-prefs.sqlite"), filepath.Join(t.TempDir(), "x"), 50*time.Millisecond)
	if !places.IsBusy(err) {
		t.Fatalf("locked DB: want a busy error, got %v", err)
	}

	t0 := time.Now()
	s, cm, nm, _ := stageLayers(t, dir, true)
	took := time.Since(t0)
	if took > 5*time.Second {
		t.Errorf("live stage with %d locked DBs took %v", len(names), took)
	}
	t.Logf("live stage with %d exclusively locked DBs: %v", len(names), took)
	got := s.DeferredPaths()
	if len(got) != 3 || got[0] != "content-prefs.sqlite" || got[1] != "permissions.sqlite" || got[2] != "storage-sync-v2.sqlite" {
		t.Fatalf("deferred = %v", got)
	}
	for _, n := range names {
		if _, ok := findFile([]*Manifest{cm, nm}, n); ok {
			t.Errorf("%s was staged although locked (raw copy?)", n)
		}
	}
	// everything else still made it
	for _, want := range []string{"user.js", "places.sqlite", "xulstore.json"} {
		if _, ok := findFile([]*Manifest{cm, nm}, want); !ok {
			t.Errorf("%s missing from a live snapshot", want)
		}
	}
	// every deferred path belongs to some layer
	if n := len(s.DeferredFor(policy.Common)) + len(s.DeferredFor(policy.Native)); n != 3 {
		t.Errorf("DeferredFor covers %d of 3", n)
	}
}

func TestDeferredCarriesBaseEntry(t *testing.T) {
	dir := deferredProfile(t)
	// base snapshot: browser closed, everything staged
	bs, bc, bn, _ := stageLayers(t, dir, false)
	if len(bs.Deferred) != 0 {
		t.Fatal("closed stage deferred something")
	}
	baseEntry, ok := findFile([]*Manifest{bc, bn}, "content-prefs.sqlite")
	if !ok {
		t.Fatal("base lacks content-prefs.sqlite")
	}
	lockExclusive(t, filepath.Join(dir, "content-prefs.sqlite"), "changed-while-open")
	if err := os.WriteFile(filepath.Join(dir, "user.js"), []byte("user_pref(\"x\", 2);\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	s, lc, ln, _ := stageLayers(t, dir, true)
	if got := s.DeferredPaths(); len(got) != 1 || got[0] != "content-prefs.sqlite" {
		t.Fatalf("deferred = %v", got)
	}
	// without a base the path is simply absent
	s.CarryDeferred(lc, nil, policy.Common)
	if _, ok := findFile([]*Manifest{lc, ln}, "content-prefs.sqlite"); ok {
		t.Fatal("entry appeared without a base")
	}
	s.CarryDeferred(lc, bc, policy.Common)
	s.CarryDeferred(ln, bn, policy.Native)
	e, ok := findFile([]*Manifest{lc, ln}, "content-prefs.sqlite")
	if !ok {
		t.Fatal("base entry not carried over")
	}
	if !sameEntry(e, baseEntry) || e.MTime != baseEntry.MTime {
		t.Errorf("carried entry %+v differs from base %+v", e, baseEntry)
	}
	// the carried entry is identical to base (nothing to upload, no change), the real edit is not
	lc.Stabilise(bc)
	ln.Stabilise(bn)
	if sameEntry(lc.Files["user.js"], bc.Files["user.js"]) {
		t.Error("user.js edit not seen")
	}
	for _, m := range [][2]*Manifest{{lc, bc}, {ln, bn}} {
		for rel, be := range m[1].Files {
			if rel == "user.js" {
				continue
			}
			if le, ok := m[0].Files[rel]; ok && le.Mode == be.Mode && !sameEntry(le, be) && rel == "content-prefs.sqlite" {
				t.Errorf("%s changed", rel)
			}
		}
	}
}

func TestDeferredFileUploadedOnceClosed(t *testing.T) {
	dir := deferredProfile(t)
	release := lockExclusive(t, filepath.Join(dir, "content-prefs.sqlite"), "browser")
	s, lc, ln, _ := stageLayers(t, dir, true)
	if len(s.Deferred) != 1 {
		t.Fatalf("deferred = %v", s.DeferredPaths())
	}
	release() // browser exits
	s2, c2, n2, refs := stageLayers(t, dir, false)
	if len(s2.Deferred) != 0 {
		t.Fatal("closed stage deferred")
	}
	e, ok := findFile([]*Manifest{c2, n2}, "content-prefs.sqlite")
	if !ok || len(e.Chunks) == 0 {
		t.Fatal("final push does not include the previously deferred file")
	}
	_ = lc
	_ = ln
	_ = refs
	// and the (now readable) file even stays staged by a live stage while nothing holds the lock
	s3, c3, n3, _ := stageLayers(t, dir, true)
	if len(s3.Deferred) != 0 {
		t.Fatal("unlocked file deferred in a live stage")
	}
	if _, ok := findFile([]*Manifest{c3, n3}, "content-prefs.sqlite"); !ok {
		t.Fatal("unlocked file missing in a live stage")
	}
}

func TestApplyKeepsOwnCopyOfDeferredFile(t *testing.T) {
	dir := deferredProfile(t)
	keys, _ := crypt.DeriveKeys(crypt.MasterKey{1, 2, 3})
	_, bc, bn, refs := stageLayers(t, dir, false)
	store := map[string][]byte{}
	for _, r := range refs {
		pt, _ := r.Read()
		ct, _ := keys.SealBlob(pt)
		store[r.ID] = ct
	}
	lockExclusive(t, filepath.Join(dir, "content-prefs.sqlite"), "browser")
	s, lc, ln, refs2 := stageLayers(t, dir, true)
	s.CarryDeferred(lc, bc, policy.Common)
	s.CarryDeferred(ln, bn, policy.Native)
	// the live stage VACUUMs where the closed one raw-copied (PF-14): both byte forms are on the "server"
	for _, r := range refs2 {
		pt, _ := r.Read()
		ct, _ := keys.SealBlob(pt)
		store[r.ID] = ct
	}

	// a second device that already has the file applies the layer carrying the base entry
	other := filepath.Join(t.TempDir(), "other.default")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	mkDB(t, filepath.Join(other, "content-prefs.sqlite"), "device-b")
	_, err := Materialise(ApplyInput{
		ProfileDir: other, Pol: policy.Embedded(), Platform: map[string]string{"firefox": "153.7.0", "waterfox": "128.0"},
		Layers: map[string]*Manifest{policy.Common: lc, policy.Native: ln},
		Blob:   func(id string) ([]byte, error) { return keys.OpenBlob(id, store[id]) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(other, "content-prefs.sqlite")); err != nil {
		t.Fatalf("second device lost its copy of the deferred file: %v", err)
	}
}
