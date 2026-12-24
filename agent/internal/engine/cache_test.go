package engine

import (
	"bytes"
	"context"
	mrand "math/rand"
	"os"
	"path/filepath"
	"testing"

	"foxsync/internal/fsutil"
	"foxsync/internal/snapshot"
)

// onServer seals the pieces, puts them on the server and returns their ids.
func (x *xfer) onServer(t *testing.T, pieces ...[]byte) (ids []string) {
	t.Helper()
	for _, p := range pieces {
		ct, err := x.keys.SealBlob(p)
		if err != nil {
			t.Fatal(err)
		}
		id := x.keys.BlobID(p)
		x.ms.blobs[id] = ct
		ids = append(ids, id)
	}
	return ids
}

func TestDamagedCacheFileIsFetchedAgain(t *testing.T) {
	ctx := context.Background()
	for name, damage := range map[string]func(ct []byte) []byte{
		"empty":              func([]byte) []byte { return nil },
		"zeros":              func(ct []byte) []byte { return make([]byte, len(ct)) },
		"cut in the header":  func(ct []byte) []byte { return ct[:10] },
		"cut in the content": func(ct []byte) []byte { return ct[:len(ct)-20] },
	} {
		t.Run(name, func(t *testing.T) {
			x := newXfer(t, true)
			pieces := [][]byte{[]byte("first piece of Alice"), []byte("second piece of Alice")}
			ids := x.onServer(t, pieces...)
			if err := fsutil.MkdirPrivate(x.e.St.BlobCacheDir()); err != nil {
				t.Fatal(err)
			}
			for _, id := range ids {
				if err := os.WriteFile(x.e.cachePath(id), damage(x.ms.blobs[id]), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			// a file cut after its first bytes is only found out when it is opened
			if name != "cut in the content" && x.e.cached(ids[0]) {
				t.Fatal("counted as cached")
			}
			var out bytes.Buffer
			if err := x.e.writeEntry(ctx, snapshot.FileEntry{Chunks: ids}, &out); err != nil {
				t.Fatal(err)
			}
			if out.String() != string(pieces[0])+string(pieces[1]) {
				t.Fatalf("got %q", out.String())
			}
			for i, id := range ids {
				ct, _ := os.ReadFile(x.e.cachePath(id))
				if pt, err := x.keys.OpenBlob(id, ct); err != nil || !bytes.Equal(pt, pieces[i]) {
					t.Fatalf("the cache file was not repaired: %v", err)
				}
			}
		})
	}
}

func TestWriteBaseTakesSharedChunksFromTheStagedFile(t *testing.T) {
	ctx := context.Background()
	x := newXfer(t, false) // one request for each blob, so they can be counted
	r := mrand.New(mrand.NewSource(1))
	pieces := make([][]byte, 6)
	var want []byte
	for i := range pieces {
		pieces[i] = make([]byte, 1000+i)
		r.Read(pieces[i])
		want = append(want, pieces[i]...)
	}
	base := snapshot.FileEntry{Chunks: x.onServer(t, pieces...)}
	// the staged file has the base's pieces but the fourth
	path := filepath.Join(t.TempDir(), "staged")
	f := &snapshot.StagedFile{StagePath: path}
	var staged []byte
	for i, p := range pieces {
		if i == 3 {
			p = []byte("what Alice changed")
		}
		staged = append(staged, p...)
		f.Chunks, f.Lens = append(f.Chunks, x.keys.BlobID(p)), append(f.Lens, len(p))
	}
	if err := os.WriteFile(path, staged, 0o600); err != nil {
		t.Fatal(err)
	}
	write := func(what string, gets int) {
		t.Helper()
		_ = os.RemoveAll(x.e.St.BlobCacheDir())
		was := x.singles("GET")
		var out bytes.Buffer
		if err := x.e.writeBase(ctx, f, base, &out); err != nil {
			t.Fatal(what, err)
		}
		if !bytes.Equal(out.Bytes(), want) {
			t.Fatalf("%s: wrong content", what)
		}
		if n := x.singles("GET") - was; n != gets {
			t.Fatalf("%s: %d requests, want %d", what, n, gets)
		}
	}
	write("shared pieces", 1)
	staged[10] ^= 1 // inside the first piece
	if err := os.WriteFile(path, staged, 0o600); err != nil {
		t.Fatal(err)
	}
	write("staged file changed", 2)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	write("staged file gone", 6)
}
