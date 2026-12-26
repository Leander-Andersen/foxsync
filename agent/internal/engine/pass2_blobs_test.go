package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/crypt"
	"foxsync/internal/snapshot"
)

// captureRig is a stick rig whose server also records the blob list of every commit.
type captureRig struct {
	*stickRig
	mu      sync.Mutex
	commits []api.CommitReq
}

func (c *captureRig) lastBlobs() map[string]bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := map[string]bool{}
	if len(c.commits) > 0 {
		for _, b := range c.commits[len(c.commits)-1].Blobs {
			out[b] = true
		}
	}
	return out
}

func newCaptureRig(t *testing.T) *captureRig {
	t.Helper()
	mk, _ := crypt.NewMasterKey()
	keys, _ := crypt.DeriveKeys(mk)
	ms := &memServer{heads: map[string]string{}, snaps: map[string]map[string]any{}, blobs: map[string][]byte{}}
	inner := ms.handler(t)
	cr := &captureRig{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/commits") {
			b, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(b))
			var in api.CommitReq
			_ = json.Unmarshal(b, &in)
			cr.mu.Lock()
			cr.commits = append(cr.commits, in)
			cr.mu.Unlock()
		}
		inner.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	cr.stickRig = &stickRig{ctx: context.Background(), ms: ms}
	cr.a, cr.ma = newDevice(t, srv, keys, "A")
	cr.b, cr.mb = newDevice(t, srv, keys, "B")
	writePrefs(t, cr.ma, `"k", "orig"`)
	if _, err := cr.a.pushStaged(cr.ctx, cr.ma, nil, nil); err != nil {
		t.Fatal(err)
	}
	return cr
}

// putLoser stores a blob on the test server and returns a file-conflict entry whose losing content is that blob (or only
// names it when store is false: a chunk the server has dropped).
func (r *stickRig) fileLoser(t *testing.T, name string, store bool, decided bool) snapshot.ConflictEntry {
	t.Helper()
	data := []byte("loser of " + name)
	id := r.a.Keys.BlobID(data)
	if store {
		ct, err := r.a.Keys.SealBlob(data)
		if err != nil {
			t.Fatal(err)
		}
		r.ms.blobs[id] = ct
	}
	other, _ := json.Marshal(snapshot.FileEntry{Size: int64(len(data)), Chunks: []string{id}})
	c := snapshot.ConflictEntry{Kind: "file", Key: name, Kept: "local", Other: other, At: 5}
	if decided {
		c.Resolved, c.ResolvedAction = 6, "keep_current"
	}
	return c
}

func (r *stickRig) putLists(t *testing.T, open, decided []snapshot.ConflictEntry) {
	t.Helper()
	_, _, man, err := r.a.LoadHeadManifest(r.ctx, r.ma.LogicalID, "common", r.head())
	if err != nil {
		t.Fatal(err)
	}
	man.Conflicts, man.Decided = open, decided
	if _, err := r.a.commitManifest(r.ctx, r.ma.LogicalID, "common", r.head(), man); err != nil {
		t.Fatal(err)
	}
}

// Use local over a head that lists an open file loser: the commit declares the loser's chunk (the list the commit carries
// is the head's, so the blob list must be built after it is put in), or the server drops it as dead.
func TestUseLocalDeclaresTheHeadsOpenLoserBlobs(t *testing.T) {
	t.Parallel()
	r := newCaptureRig(t)
	loser := r.fileLoser(t, "user.js", true, false)
	r.putLists(t, []snapshot.ConflictEntry{loser}, nil)
	f, _ := loser.OtherFile()
	st, err := r.a.stage(r.ma, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Cleanup()
	if _, err := r.a.useLocalLayer(r.ctx, r.ma, st, layersOf(r.ma)[0]); err != nil {
		t.Fatal(err)
	}
	if !r.lastBlobs()[f.Chunks[0]] {
		t.Errorf("the commit did not declare the open loser's chunk: %v", r.lastBlobs())
	}
}

// Make current of an old snapshot over a head that lists an open file loser declares that loser, not the old snapshot's.
func TestMakeCurrentDeclaresTheHeadsOpenLoserBlobs(t *testing.T) {
	t.Parallel()
	r := newCaptureRig(t)
	old := r.head()
	loser := r.fileLoser(t, "user.js", true, false)
	r.putLists(t, []snapshot.ConflictEntry{loser}, nil)
	f, _ := loser.OtherFile()
	if _, err := r.a.MakeCurrent(r.ctx, r.ma.LogicalID, "common", old); err != nil {
		t.Fatal(err)
	}
	if !r.lastBlobs()[f.Chunks[0]] {
		t.Errorf("the commit did not declare the open loser's chunk: %v", r.lastBlobs())
	}
}

// A decided file loser never pins content: a head that lists one whose chunk is gone still commits, still pulls, and later
// commits do not declare it.
func TestDecidedLoserWithMissingBlobDoesNotBreakTheLayer(t *testing.T) {
	t.Parallel()
	r := newCaptureRig(t)
	gone := r.fileLoser(t, "user.js", false, true)
	r.putLists(t, nil, []snapshot.ConflictEntry{gone})
	f, _ := gone.OtherFile()
	if _, err := r.b.PullProfile(r.ctx, r.mb); err != nil {
		t.Fatalf("pull: %v", err)
	}
	writePrefs(t, r.ma, `"k", "changed"`)
	res, err := r.a.pushStaged(r.ctx, r.ma, nil, nil)
	if err != nil || (res[0].Status != StPushed && res[0].Status != StMerged) {
		t.Fatalf("push: %+v %v", res, err)
	}
	if r.lastBlobs()[f.Chunks[0]] {
		t.Error("a decided loser's chunk is still declared")
	}
	if _, err := r.a.MakeCurrent(r.ctx, r.ma.LogicalID, "common", r.head()); err != nil {
		t.Fatalf("make current: %v", err)
	}
}

// An open loser whose content the server dropped is removed from the list when make current commits over the head.
func TestMakeCurrentDropsOpenLoserWhoseBlobIsGone(t *testing.T) {
	t.Parallel()
	r := newCaptureRig(t)
	old := r.head()
	gone := r.fileLoser(t, "user.js", true, false)
	r.putLists(t, []snapshot.ConflictEntry{gone}, nil)
	f, _ := gone.OtherFile()
	delete(r.ms.blobs, f.Chunks[0]) // retention removed it
	if _, err := r.a.MakeCurrent(r.ctx, r.ma.LogicalID, "common", old); err != nil {
		t.Fatal(err)
	}
	if n := headOpenCount(t, r.stickRig); n != 0 {
		t.Errorf("%d open entries left", n)
	}
}

// A merge cleans twins out of the head's open list (one commit), and a second run commits nothing.
func TestMergeCleansTwinsInTheHeadOnce(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	setK(t, r.ma, "from-A", 100*time.Second)
	if _, err := r.a.pushStaged(r.ctx, r.ma, nil, nil); err != nil {
		t.Fatal(err)
	}
	setK(t, r.mb, "from-B", 200*time.Second)
	release := holdProfileOpen(t, r.mb.Path)
	defer release()
	if res, err := r.b.pushStaged(r.ctx, r.mb, nil, nil); err != nil || res[0].Status != StMerged {
		t.Fatalf("want a merge, got %+v %v", res, err)
	}
	_, _, man, _ := r.a.LoadHeadManifest(r.ctx, r.ma.LogicalID, "common", r.head())
	twin := man.Conflicts[0]
	twin.Kept, twin.At = map[string]string{"local": "remote", "remote": "local"}[twin.Kept], twin.At+1
	man.Conflicts = append(man.Conflicts, twin)
	if _, err := r.a.commitManifest(r.ctx, r.ma.LogicalID, "common", r.head(), man); err != nil {
		t.Fatal(err)
	}
	s1, _ := r.b.St.Base(r.mb.Key(), "common")
	local := *man
	local.Conflicts, local.Decided = nil, nil
	run := func() string {
		id, err := (&ThreeWay{Attempts: 2}).Resolve(r.ctx, r.b, Conflict{ProfileID: r.mb.LogicalID, Layer: "common", Base: s1, RemoteHead: r.head(), Local: &local})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	before := r.head()
	if id := run(); id == before {
		t.Fatal("the merge left the twins in the head")
	}
	if n := headOpenCount(t, r); n != 1 {
		t.Fatalf("open entries after the merge: %d", n)
	}
	h := r.head()
	if id := run(); id != h || r.head() != h {
		t.Fatal("a second run committed again")
	}
}
