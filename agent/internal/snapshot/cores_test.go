package snapshot

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	mrand "math/rand"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"foxsync/internal/cdc"
	"foxsync/internal/policy"
)

// severalCores makes the work run side by side on any computer.
func severalCores(t *testing.T) {
	was := runtime.GOMAXPROCS(8)
	t.Cleanup(func() { runtime.GOMAXPROCS(was) })
}

func TestHashAllMatchesAPlainLoop(t *testing.T) {
	severalCores(t)
	keys, dir, r := testKeys(), t.TempDir(), mrand.New(mrand.NewSource(3))
	sizes := []int{0, 1, 100, 1 << 16, 1 << 20, cdc.MaxSize, cdc.MaxSize + 1, 2*cdc.MaxSize + 5, 5 << 20}
	for range 60 {
		sizes = append(sizes, r.Intn(100000))
	}
	files := map[string]*StagedFile{}
	for i, n := range sizes {
		b := make([]byte, n)
		r.Read(b)
		p := filepath.Join(dir, fmt.Sprint(i))
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		files[fmt.Sprintf("f%03d", i)] = &StagedFile{StagePath: p, Size: int64(n)}
	}
	if err := hashAll(files, keys); err != nil {
		t.Fatal(err)
	}
	for rel, f := range files {
		fh, err := os.Open(f.StagePath)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		var lens []int
		for ck := cdc.New(fh, f.Size, nil); ; {
			b, err := ck.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			ids, lens = append(ids, keys.BlobID(b)), append(lens, len(b))
		}
		fh.Close()
		if !slices.Equal(f.Chunks, ids) || !slices.Equal(f.Lens, lens) {
			t.Fatalf("%s (%d bytes): %d chunks, want %d", rel, f.Size, len(f.Chunks), len(ids))
		}
	}
	files["f010"].StagePath = filepath.Join(dir, "not there")
	if err := hashAll(files, keys); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("missing staged file:", err)
	}
}

func TestEachBlobKeepsOrderAndStopsAtTheFirstError(t *testing.T) {
	severalCores(t)
	var ids []string
	for i := range 80 {
		ids = append(ids, fmt.Sprint(i))
	}
	var running, started atomic.Int64
	bad := map[string]bool{}
	read := func(id string) ([]byte, error) {
		running.Add(1)
		started.Add(1)
		defer running.Add(-1)
		time.Sleep(time.Duration(mrand.Intn(3000)) * time.Microsecond)
		if bad[id] {
			return nil, errors.New("bad " + id)
		}
		return []byte(id), nil
	}
	var got []string
	use := func(b []byte) error { got = append(got, string(b)); return nil }
	if err := EachBlob(ids, read, use); err != nil || !slices.Equal(got, ids) {
		t.Fatal(err, got)
	}

	bad["30"], bad["31"], bad["32"] = true, true, true
	got = nil
	started.Store(0)
	err := EachBlob(ids, read, use)
	if err == nil || err.Error() != "bad 30" || !slices.Equal(got, ids[:30]) {
		t.Fatal(err, got)
	}
	if running.Load() != 0 {
		t.Fatalf("%d still running after the return", running.Load())
	}
	if n := started.Load(); n > 30+8 {
		t.Fatalf("%d read after the failure at 30", n)
	}

	clear(bad)
	stop := errors.New("disk full")
	got = nil
	err = EachBlob(ids, read, func(b []byte) error {
		if string(b) == "10" {
			return stop
		}
		return use(b)
	})
	if !errors.Is(err, stop) || !slices.Equal(got, ids[:10]) || running.Load() != 0 {
		t.Fatal(err, got, running.Load())
	}
}

func TestInOrderDropsWhatWasNotUsed(t *testing.T) {
	severalCores(t)
	var made, used, dropped atomic.Int64
	err := inOrder(50, func(i int) (int, error) {
		made.Add(1)
		return i, nil
	}, func(i, v int) error {
		if i == 7 {
			return errors.New("stop")
		}
		used.Add(1)
		return nil
	}, func(int) { dropped.Add(1) })
	if err == nil || used.Load() != 7 || dropped.Load() == 0 || made.Load() != used.Load()+1+dropped.Load() {
		t.Fatalf("%v: made %d, used %d, dropped %d", err, made.Load(), used.Load(), dropped.Load())
	}
}

func TestFailedMaterialiseLeavesNoTemporaryFiles(t *testing.T) {
	severalCores(t)
	for _, where := range []string{"reading", "finishing"} {
		prof := t.TempDir()
		files := map[string]FileEntry{}
		for i := range 30 {
			n := fmt.Sprintf("chrome/f%02d.css", i)
			files[n] = FileEntry{Mode: 0o644, MTime: 1, Size: 1, Chunks: []string{n}}
		}
		if where == "finishing" { // a folder is in the way of the new file
			if err := os.MkdirAll(filepath.Join(prof, "chrome/f05.css/x"), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		_, err := Materialise(ApplyInput{ProfileDir: prof, Pol: policy.Embedded(), Layers: map[string]*Manifest{policy.Common: {V: 1, Layer: policy.Common, Files: files}},
			Blob: func(id string) ([]byte, error) {
				if where == "reading" && id == "chrome/f05.css" {
					time.Sleep(20 * time.Millisecond) // the ones behind it are ready by then
					return nil, errors.New("gone")
				}
				return []byte("x"), nil
			}})
		if err == nil {
			t.Fatal(where, "no error")
		}
		left, _ := filepath.Glob(filepath.Join(prof, "chrome", ".foxsync-tmp-*"))
		if len(left) != 0 {
			t.Fatalf("%s: left behind %v", where, left)
		}
	}
}

func TestStagingOnSeveralCoresGivesTheSameResult(t *testing.T) {
	severalCores(t)
	prof, r := t.TempDir(), mrand.New(mrand.NewSource(5))
	for i := range 200 {
		b := make([]byte, r.Intn(30000))
		if i%50 == 0 {
			b = make([]byte, 3<<20)
		}
		r.Read(b)
		wr(t, prof, fmt.Sprintf("chrome/f%03d.css", i), string(b), 0o600)
	}
	wr(t, prof, "prefs.js", `user_pref("browser.startup.homepage", "https://example.org");`+"\n", 0o600)
	for _, name := range []string{"permissions.sqlite", "content-prefs.sqlite", "storage-sync-v2.sqlite", "chrome/one.sqlite", "chrome/two.sqlite"} {
		db, err := sql.Open("sqlite", filepath.Join(prof, name))
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT); INSERT INTO t (v) VALUES (?), (?)`, strings.Repeat("Alice", 5000), name)
		if err != nil {
			t.Fatal(err)
		}
		db.Close()
	}
	keys := testKeys()
	layers := func() map[string]string {
		s, err := StageWith(prof, t.TempDir(), policy.Embedded(), StageOpts{})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Cleanup()
		out := map[string]string{}
		for _, l := range []struct{ name, target string }{{"common", policy.Common}, {"firefox", policy.Native}} {
			m, _, err := BuildLayer(s, l.name, l.target, keys)
			if err != nil {
				t.Fatal(err)
			}
			for rel, f := range m.Files {
				out[l.name+"/"+rel] = fmt.Sprint(f.Size, f.Chunks)
			}
		}
		return out
	}
	many := layers()
	runtime.GOMAXPROCS(1)
	one := layers()
	if len(one) < 204 {
		t.Fatalf("only %d files", len(one))
	}
	if len(one) != len(many) {
		t.Fatalf("%d files on one core, %d on several", len(one), len(many))
	}
	for rel, v := range one {
		if many[rel] != v {
			t.Fatalf("%s differs", rel)
		}
	}
}
