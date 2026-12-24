package engine

import (
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"foxsync/internal/snapshot"
)

// A cache file from before a power cut can have a good start and no end: the download of a layer notices, so that a
// restore does not stop part-way.
func TestCutCacheFileIsNoticedBeforeARestore(t *testing.T) {
	r := newStickRig(t)
	if err := os.MkdirAll(filepath.Join(r.ma.Path, "chrome"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.ma.Path, "chrome", "c.css"), []byte(strings.Repeat("c", 9000)), 0o600); err != nil {
		t.Fatal(err)
	}
	if o := r.a.SyncProfile(r.ctx, r.ma); o.Err != nil {
		t.Fatal(o.Err)
	}
	man, _, err := r.b.fetchLayer(r.ctx, r.mb.LogicalID, "common", r.head(), true)
	if err != nil {
		t.Fatal(err)
	}
	id := man.Files["chrome/c.css"].Chunks[0]
	p := r.b.cachePath(id)
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b[:len(b)-20], 0o600); err != nil {
		t.Fatal(err)
	}
	opened.Delete(p) // a new process
	r.ms.setFail(func(w http.ResponseWriter, q *http.Request) bool {
		if strings.HasSuffix(q.URL.Path, id) {
			w.WriteHeader(404)
			return true
		}
		return false
	})
	if _, _, err := r.b.fetchLayer(r.ctx, r.mb.LogicalID, "common", r.head(), true); err == nil {
		t.Fatal("the cut file counted as downloaded")
	}
}

func TestStaleHeadIsAskedAgain(t *testing.T) {
	r := newStickRig(t)
	old := r.head()
	setK(t, r.ma, "v2", time.Hour)
	if _, err := r.a.pushStaged(r.ctx, r.ma, nil, nil); err != nil {
		t.Fatal(err)
	}
	now := r.head()
	if _, _, err := r.b.fetchLayer(r.ctx, r.mb.LogicalID, "common", now, true); err != nil {
		t.Fatal(err)
	}
	head, man, _, err := r.b.fetchHead(r.ctx, r.mb.LogicalID, "common", old)
	if err != nil || head != now || man == nil {
		t.Fatal(head, err)
	}
	r.ms.heads[r.ma.LogicalID+"/common"] = old // a server that really offers an older one
	if _, _, _, err := r.b.fetchHead(r.ctx, r.mb.LogicalID, "common", old); err == nil {
		t.Fatal("an older snapshot was taken")
	}
}

func TestDownloadedBlobsAreOpenedAFewAtATime(t *testing.T) {
	x := newXfer(t, true)
	ids := x.onServer(t, []byte("first piece of Alice"), []byte("second piece of Alice"))
	var held []func()
	for range max(1, min(8, runtime.GOMAXPROCS(0)/2)) { // all turns there are
		held = append(held, snapshot.Opening())
	}
	done := make(chan error)
	go func() { done <- x.e.fetchBlobs(t.Context(), ids) }()
	select {
	case <-done:
		t.Error("opened without a turn")
		done = nil
	case <-time.After(300 * time.Millisecond):
	}
	for _, f := range held {
		f()
	}
	if done != nil {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

func TestNoIndexWithoutTheManifestOfALayer(t *testing.T) {
	r := newStickRig(t)
	sid := r.head()
	man, _, err := r.b.fetchLayer(r.ctx, r.mb.LogicalID, "common", sid, true)
	if err != nil {
		t.Fatal(err)
	}
	record := func(pre map[string]string) bool {
		r.b.St.DropIndex(r.mb.Key())
		files, err := snapshot.TakeSeen(r.mb.Path, r.b.Pol, false)
		if err != nil {
			t.Fatal(err)
		}
		r.b.recordApplied(r.ctx, r.mb, map[string]string{"common": sid}, map[string]*snapshot.Manifest{"common": man}, pre, nil, &seenProfile{files: files})
		_, err = os.Stat(r.b.St.IndexPath(r.mb.Key()))
		return err == nil
	}
	other := layersOf(r.mb)[1].Name
	if record(map[string]string{other: sid[:len(sid)-1] + "Z"}) {
		t.Fatal("an index was saved")
	}
}
