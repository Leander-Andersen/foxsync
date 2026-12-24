package snapshot

import (
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"foxsync/internal/crypt"
	"foxsync/internal/policy"
)

var idxPlatform = map[string]string{"firefox": "153.7.0", "waterfox": "128.0"}

// ageProfile gives every file an old mtime so nothing is within the racy window.
func ageProfile(t *testing.T, dir string) {
	t.Helper()
	old := time.Now().Add(-time.Hour)
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			_ = os.Chtimes(p, old, old)
		}
		return nil
	})
}

type roundResult struct {
	st       *Staged
	common   *Manifest
	native   *Manifest
	copied   int64
	hashed   int64
	reusedFn func(rel string) bool
}

func round(t *testing.T, dir string, idx *FileIndex) roundResult {
	t.Helper()
	keys, _ := crypt.DeriveKeys(crypt.MasterKey{4, 5, 6})
	c0, h0 := Stats.Copied.Load(), Stats.Hashed.Load()
	st, err := StageWith(dir, t.TempDir(), policy.Embedded(), StageOpts{Platform: idxPlatform, Index: idx})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Cleanup)
	cm, _, err := BuildLayer(st, "common", policy.Common, keys)
	if err != nil {
		t.Fatal(err)
	}
	nm, _, err := BuildLayer(st, "waterfox", policy.Native, keys)
	if err != nil {
		t.Fatal(err)
	}
	return roundResult{st: st, common: cm, native: nm, copied: Stats.Copied.Load() - c0, hashed: Stats.Hashed.Load() - h0,
		reusedFn: func(rel string) bool { f := st.byRel[rel]; return f != nil && f.Reused }}
}

func canon(t *testing.T, m *Manifest) string {
	t.Helper()
	b, err := m.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	return string(Canonical(b))
}

// needFileSig skips a test of the file index fast path on a system without a file fingerprint.
func needFileSig(t *testing.T) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "x")
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := SigOfPath(p); !ok {
		t.Skip("no file fingerprint on this system (by design): nothing is reused")
	}
}

func indexProfile(t *testing.T) (string, *FileIndex, roundResult) {
	dir := fakeProfile(t)
	_ = os.Remove(filepath.Join(dir, "places.sqlite-wal")) // a closed browser has none
	ageProfile(t, dir)
	r1 := round(t, dir, nil)
	idx := r1.st.Index(IndexEnv("test"))
	return dir, idx, r1
}

// A second round on an untouched profile copies and hashes only what is always processed
// (extensions.json, places.sqlite), reuses the rest and builds identical manifests.
func TestIndexReusesUnchangedFiles(t *testing.T) {
	needFileSig(t)
	dir, idx, r1 := indexProfile(t)
	if r1.hashed == 0 || r1.copied == 0 {
		t.Fatalf("first round did no work? copied=%d hashed=%d", r1.copied, r1.hashed)
	}
	if !idx.Complete {
		t.Fatalf("index should be complete (warnings %v)", r1.st.Warnings)
	}
	if !IndexUnchanged(dir, policy.Embedded(), idx, false) {
		t.Fatal("untouched profile reported as changed")
	}
	r2 := round(t, dir, idx)
	for _, rel := range []string{"user.js", "chrome/userChrome.css", "xulstore.json", "persdict.dat"} {
		if !r2.reusedFn(rel) {
			t.Errorf("%s was not reused", rel)
		}
	}
	if r2.copied >= r1.copied || r2.hashed >= r1.hashed {
		t.Errorf("second round did not save work: copied %d->%d hashed %d->%d", r1.copied, r2.copied, r1.hashed, r2.hashed)
	}
	if canon(t, r1.common) != canon(t, r2.common) || canon(t, r1.native) != canon(t, r2.native) {
		t.Error("manifest differs between a full and an index-assisted round")
	}
}

// A one-byte change in a same-size file with a changed mtime must be seen.
func TestIndexDetectsSameSizeChange(t *testing.T) {
	needFileSig(t)
	dir, idx, r1 := indexProfile(t)
	p := filepath.Join(dir, "chrome", "userChrome.css")
	b, _ := os.ReadFile(p)
	b[0] ^= 1
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(-30 * time.Minute)
	_ = os.Chtimes(p, later, later)
	if IndexUnchanged(dir, policy.Embedded(), idx, false) {
		t.Fatal("same-size change not detected by the stat walk")
	}
	r2 := round(t, dir, idx)
	if r2.reusedFn("chrome/userChrome.css") {
		t.Fatal("changed file was reused")
	}
	if reflect.DeepEqual(r1.common.Files["chrome/userChrome.css"].Chunks, r2.common.Files["chrome/userChrome.css"].Chunks) {
		t.Fatal("changed file kept its old chunk ids")
	}
	if !r2.reusedFn("user.js") {
		t.Error("untouched file should still be reused")
	}
}

// Same mtime restored, different size (and the same-size/same-mtime trick): the signature still differs.
func TestIndexDetectsSameMtimeChanges(t *testing.T) {
	dir, idx, _ := indexProfile(t)
	p := filepath.Join(dir, "user.js")
	fi, _ := os.Stat(p)
	if err := os.WriteFile(p, []byte("user_pref(\"x\", 12345);\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(p, fi.ModTime(), fi.ModTime()) // different size, identical mtime
	if IndexUnchanged(dir, policy.Embedded(), idx, false) {
		t.Fatal("different size with the same mtime not detected")
	}
	if r := round(t, dir, idx); r.reusedFn("user.js") {
		t.Fatal("resized file was reused")
	}

	// same size, same mtime restored: ctime still moves
	dir, idx, _ = indexProfile(t)
	p = filepath.Join(dir, "user.js")
	fi, _ = os.Stat(p)
	b, _ := os.ReadFile(p)
	b[len(b)-2] = '9'
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(p, fi.ModTime(), fi.ModTime())
	if IndexUnchanged(dir, policy.Embedded(), idx, false) {
		t.Fatal("same size and mtime (different ctime) not detected")
	}
}

func TestIndexDistrustsSQLiteSideFilesAndNewFiles(t *testing.T) {
	needFileSig(t)
	dir, idx, _ := indexProfile(t)
	if !IndexUnchanged(dir, policy.Embedded(), idx, false) {
		t.Fatal("precondition")
	}
	if err := os.WriteFile(filepath.Join(dir, "places.sqlite-wal"), []byte("w"), 0o600); err != nil {
		t.Fatal(err)
	}
	if IndexUnchanged(dir, policy.Embedded(), idx, false) {
		t.Fatal("a -wal file next to a database must force the full path")
	}
	_ = os.Remove(filepath.Join(dir, "places.sqlite-wal"))
	ageProfile(t, dir) // places.sqlite untouched, but ctime moved by Chtimes: index no longer matches
	if IndexUnchanged(dir, policy.Embedded(), idx, false) {
		t.Fatal("ctime change must be noticed")
	}
	dir, idx, _ = indexProfile(t)
	wr(t, dir, "chrome/new.css", "x", 0o644)
	if IndexUnchanged(dir, policy.Embedded(), idx, false) {
		t.Fatal("a new file must be noticed")
	}
	dir, idx, _ = indexProfile(t)
	_ = os.Remove(filepath.Join(dir, "user.js"))
	if IndexUnchanged(dir, policy.Embedded(), idx, false) {
		t.Fatal("a removed file must be noticed")
	}
}

func TestIndexRacyFilesAreNotTrusted(t *testing.T) {
	dir := fakeProfile(t)
	_ = os.Remove(filepath.Join(dir, "places.sqlite-wal"))
	r := round(t, dir, nil) // files were written just now: within the racy window
	idx := r.st.Index(IndexEnv("test"))
	if IndexUnchanged(dir, policy.Embedded(), idx, false) {
		t.Fatal("freshly written files must not yield a 'nothing changed' verdict")
	}
	if r2 := round(t, dir, idx); r2.reusedFn("user.js") {
		t.Fatal("racy file reused")
	}
}

func TestIndexSaveLoadAndEnv(t *testing.T) {
	_, idx, _ := indexProfile(t)
	p := filepath.Join(t.TempDir(), "idx", "a.json")
	if err := SaveIndex(p, idx); err != nil {
		t.Fatal(err)
	}
	if LoadIndex(p, idx.Env) == nil {
		t.Fatal("round trip failed")
	}
	if LoadIndex(p, IndexEnv("other")) != nil {
		t.Fatal("an index of another environment must be ignored")
	}
	old := AgentVersion
	AgentVersion = "9.9.9"
	defer func() { AgentVersion = old }()
	if IndexEnv("test") == idx.Env {
		t.Fatal("agent version must be part of the environment")
	}
}

// A closed database without side files and the same database staged live give the same bytes, so a browser that only
// opened it makes no commit; the copy is not the live file's bytes, so it is not flagged plain.
func TestClosedSQLiteStagedCanonically(t *testing.T) {
	needFileSig(t)
	dir := fakeProfile(t)
	_ = os.Remove(filepath.Join(dir, "places.sqlite-wal"))
	r := round(t, dir, nil)
	closed, _ := os.ReadFile(r.st.Files["places.sqlite"].StagePath)
	if r.st.Files["places.sqlite"].Plain {
		t.Error("a canonical copy must not be flagged plain")
	}
	if r.st.Bookmarks == nil {
		t.Error("bookmarks must still be extracted")
	}
	wr(t, dir, "places.sqlite-wal", "", 0o600)
	r = round(t, dir, nil)
	if live, _ := os.ReadFile(r.st.Files["places.sqlite"].StagePath); string(live) != string(closed) {
		t.Error("the same database staged closed and with a -wal file gives different bytes")
	}
}
