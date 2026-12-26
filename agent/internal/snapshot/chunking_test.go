package snapshot

import (
	"math/rand"
	"os"
	"path/filepath"
	"testing"
	"time"

	"foxsync/internal/cdc"
	"foxsync/internal/crypt"
	"foxsync/internal/policy"
)

func bigProfile(t *testing.T, data []byte) string {
	dir := fakeProfile(t)
	_ = os.Remove(filepath.Join(dir, "places.sqlite-wal"))
	if err := os.WriteFile(filepath.Join(dir, "chrome", "big.bin"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	ageProfile(t, dir)
	return dir
}

func randBytes(seed int64, n int) []byte {
	b := make([]byte, n)
	rand.New(rand.NewSource(seed)).Read(b)
	return b
}

// Chunks of a big file are content-defined (several, within bounds), cover the file exactly, and the
// ChunkRefs of a fresh stage and of an index-reused stage name the same bytes.
func TestBuildLayerContentDefinedChunks(t *testing.T) {
	data := randBytes(1, 21<<20+777)
	dir := bigProfile(t, data)

	r1 := round(t, dir, nil)
	e1 := r1.common.Files["chrome/big.bin"]
	if len(e1.Chunks) < 50 || len(e1.Chunks) > 200 {
		t.Fatalf("%d chunks for 21 MiB", len(e1.Chunks))
	}
	f1 := r1.st.byRel["chrome/big.bin"]
	if len(f1.Lens) != len(e1.Chunks) {
		t.Fatalf("lens %d chunks %d", len(f1.Lens), len(e1.Chunks))
	}
	var tot int
	for i, n := range f1.Lens {
		if n > cdc.MaxSize || (n < cdc.MinSize && i != len(f1.Lens)-1) {
			t.Errorf("chunk %d has length %d", i, n)
		}
		tot += n
	}
	if int64(tot) != e1.Size || e1.Size != int64(len(data)) {
		t.Fatalf("chunks cover %d of %d", tot, len(data))
	}

	idx := r1.st.Index(IndexEnv("test"))
	// the index must survive a save/load (lens included)
	p := filepath.Join(t.TempDir(), "idx.json")
	if err := SaveIndex(p, idx); err != nil {
		t.Fatal(err)
	}
	idx = LoadIndex(p, IndexEnv("test"))
	if idx == nil {
		t.Fatal("index did not load")
	}
	r2 := round(t, dir, idx)
	fi, err := os.Lstat(filepath.Join(dir, "chrome", "big.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := sigOf(fi); ok && !r2.reusedFn("chrome/big.bin") { // no file fingerprint (Windows): nothing is reused, by design
		t.Fatal("big file not reused")
	}
	if canon(t, r1.common) != canon(t, r2.common) {
		t.Fatal("reused round built a different manifest")
	}
	// the refs of the reused round read back the right bytes
	keys2, _ := crypt.DeriveKeys(crypt.MasterKey{4, 5, 6})
	_, refs, err := BuildLayer(r2.st, "common", policy.Common, keys2)
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, ref := range refs {
		if ref.Path == "" {
			continue
		}
		pt, err := ref.Read()
		if err != nil {
			t.Fatal(err)
		}
		if keys2.BlobID(pt) != ref.ID {
			t.Fatalf("ref %s reads other bytes", ref.ID[:8])
		}
		found++
	}
	if found < len(e1.Chunks) {
		t.Fatalf("only %d readable refs", found)
	}
}

// A small edit in the middle of a big file changes one or two chunks, not the rest.
func TestBuildLayerEditTouchesFewChunks(t *testing.T) {
	data := randBytes(2, 24<<20)
	dir := bigProfile(t, data)
	r1 := round(t, dir, nil)
	// insert 5 bytes at 9 MiB (everything after moves by 5): a fixed split would change every later chunk
	edited := append(append(append([]byte{}, data[:9<<20]...), 1, 2, 3, 4, 5), data[9<<20:]...)
	if err := os.WriteFile(filepath.Join(dir, "chrome", "big.bin"), edited, 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	_ = os.Chtimes(filepath.Join(dir, "chrome", "big.bin"), old, old)
	r2 := round(t, dir, nil)
	a, b := r1.common.Files["chrome/big.bin"].Chunks, r2.common.Files["chrome/big.bin"].Chunks
	in := map[string]bool{}
	for _, id := range a {
		in[id] = true
	}
	changed := 0
	for _, id := range b {
		if !in[id] {
			changed++
		}
	}
	if changed == 0 || changed > 3 {
		t.Fatalf("%d of %d chunks changed", changed, len(b))
	}
}
