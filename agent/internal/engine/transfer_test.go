package engine

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"foxsync/internal/api"
	"foxsync/internal/crypt"
	"foxsync/internal/snapshot"
)

func TestPaceAdapts(t *testing.T) {
	clock := time.Unix(0, 0)
	p := newPace(2, 16)
	p.now = func() time.Time { return clock }
	p.since = clock
	// a round is as many jobs as run at once; it takes one second whatever it moves
	round := func(total int64) int {
		n := p.limit
		clock = clock.Add(time.Second)
		for i := range n {
			b := total / int64(n)
			if i == 0 {
				b += total % int64(n)
			}
			p.moved(b)
		}
		return p.limit
	}
	for i, c := range []struct {
		bytes int64
		limit int
	}{{1000, 4}, {2000, 8}, {4000, 16}, {8000, 16}, {8000, 12}, {20000, 12}} {
		if got := round(c.bytes); got != c.limit {
			t.Fatalf("round %d: limit %d, want %d", i, got, c.limit)
		}
	}
	for _, want := range []int{6, 3, 1, 1} {
		if p.strained(); p.limit != want {
			t.Fatalf("after a failure: %d, want %d", p.limit, want)
		}
	}
	if got := round(1 << 30); got != 1 {
		t.Fatalf("grew again after failures: %d", got)
	}
	if a, b := newPace(0, 0), newPace(9, 4); a.limit != 1 || a.top != 1 || b.limit != 4 {
		t.Fatalf("limits: %d/%d %d", a.limit, a.top, b.limit)
	}
}

func TestPaceRun(t *testing.T) {
	var mu sync.Mutex
	running, most := 0, 0
	done := map[int]int{}
	p := newPace(2, 5)
	err := p.run(context.Background(), 60, func(_ context.Context, i int) (int64, error) {
		mu.Lock()
		running++
		most = max(most, running)
		mu.Unlock()
		time.Sleep(2 * time.Millisecond)
		mu.Lock()
		running--
		done[i]++
		mu.Unlock()
		return 1000, nil
	})
	if err != nil || len(done) != 60 || most > 5 || most < 2 {
		t.Fatalf("%v, %d jobs, at most %d at once", err, len(done), most)
	}
	for i, n := range done {
		if n != 1 {
			t.Fatalf("job %d ran %d times", i, n)
		}
	}

	// the first real error is returned, not that of a job that was stopped because of it
	boom := errors.New("boom")
	started := 0
	err = newPace(4, 4).run(context.Background(), 100, func(ctx context.Context, i int) (int64, error) {
		mu.Lock()
		started++
		mu.Unlock()
		if i == 3 {
			return 0, boom
		}
		<-ctx.Done()
		return 0, ctx.Err()
	})
	if !errors.Is(err, boom) || started != 4 {
		t.Fatalf("%v after %d jobs", err, started)
	}

	ctx, cancel := context.WithCancel(context.Background())
	err = newPace(1, 1).run(ctx, 10, func(context.Context, int) (int64, error) { cancel(); return 1, nil })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("stopped from outside: %v", err)
	}
}

// xfer is one device and a server whose requests are counted; hook may answer one itself.
type xfer struct {
	e    *Engine
	ms   *memServer
	keys *crypt.Keys
	mu   sync.Mutex
	seen map[string]int // "METHOD path"
	hook func(w http.ResponseWriter, r *http.Request, body []byte, nth int) bool
}

func (x *xfer) count(k string) int { x.mu.Lock(); defer x.mu.Unlock(); return x.seen[k] }

// singles is the number of requests for one blob, by method.
func (x *xfer) singles(method string) (n int) {
	x.mu.Lock()
	defer x.mu.Unlock()
	for k, v := range x.seen {
		if id, ok := strings.CutPrefix(k, method+" /api/blobs/"); ok && len(id) == 64 {
			n += v
		}
	}
	return n
}

func newXfer(t *testing.T, bundles bool) *xfer {
	mk, _ := crypt.NewMasterKey()
	keys, err := crypt.DeriveKeys(mk)
	if err != nil {
		t.Fatal(err)
	}
	x := &xfer{keys: keys, seen: map[string]int{}, ms: &memServer{heads: map[string]string{}, snaps: map[string]map[string]any{}, blobs: map[string][]byte{}, bundles: bundles}}
	h := x.ms.handler(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		x.mu.Lock()
		k := r.Method + " " + r.URL.Path
		x.seen[k]++
		nth := x.seen[k]
		x.mu.Unlock()
		if x.hook != nil && x.hook(w, r, body, nth) {
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	x.e, _ = newDevice(t, srv, keys, "A")
	return x
}

// chunks makes n different pieces in one file.
func chunks(t *testing.T, keys *crypt.Keys, n int) (refs []snapshot.ChunkRef, plain map[string]string) {
	path := filepath.Join(t.TempDir(), "staged")
	var all []byte
	plain = map[string]string{}
	for i := range n {
		b := []byte(strings.Repeat("Alice ", 20) + strings.Repeat("x", i))
		id := keys.BlobID(b)
		refs = append(refs, snapshot.ChunkRef{ID: id, Path: path, Off: int64(len(all)), Len: len(b)})
		plain[id] = string(b)
		all = append(all, b...)
	}
	if err := os.WriteFile(path, all, 0o600); err != nil {
		t.Fatal(err)
	}
	return refs, plain
}

func missingAll(plain map[string]string) map[string]bool {
	m := map[string]bool{}
	for id := range plain {
		m[id] = true
	}
	return m
}

func (x *xfer) checkStored(t *testing.T, plain map[string]string) {
	t.Helper()
	x.ms.mu.Lock()
	defer x.ms.mu.Unlock()
	if len(x.ms.blobs) != len(plain) {
		t.Fatalf("server has %d blobs, want %d", len(x.ms.blobs), len(plain))
	}
	for id, ct := range x.ms.blobs {
		if pt, err := x.keys.OpenBlob(id, ct); err != nil || string(pt) != plain[id] {
			t.Fatalf("blob %s: %v", id[:8], err)
		}
	}
}

// download fetches everything into an empty cache and checks that exactly that is in it.
func (x *xfer) download(t *testing.T, plain map[string]string) {
	t.Helper()
	var ids []string
	for id := range plain {
		ids = append(ids, id)
	}
	if err := x.e.fetchBlobs(context.Background(), ids); err != nil {
		t.Fatal(err)
	}
	ents, err := os.ReadDir(x.e.St.BlobCacheDir())
	if err != nil || len(ents) != len(plain) {
		t.Fatalf("%d files in the cache, want %d (%v)", len(ents), len(plain), err)
	}
	for id, want := range plain {
		ct, err := os.ReadFile(x.e.cachePath(id))
		if err != nil {
			t.Fatal(err)
		}
		if pt, err := x.keys.OpenBlob(id, ct); err != nil || string(pt) != want {
			t.Fatalf("cache %s: %v", id[:8], err)
		}
	}
}

func TestTransfersWithBundles(t *testing.T) {
	x := newXfer(t, true)
	refs, plain := chunks(t, x.keys, 150)
	if err := x.e.uploadRefs(context.Background(), refs, missingAll(plain)); err != nil {
		t.Fatal(err)
	}
	x.checkStored(t, plain)
	x.download(t, plain)
	if x.singles("PUT") != 0 || x.singles("GET") != 0 || x.count("POST /api/blobs/put") != 3 || x.count("POST /api/blobs/get") == 0 {
		t.Fatalf("requests: %d PUT, %d GET, %d bundles up", x.singles("PUT"), x.singles("GET"), x.count("POST /api/blobs/put"))
	}
}

func TestTransfersWithOldServer(t *testing.T) {
	x := newXfer(t, false)
	refs, plain := chunks(t, x.keys, 150)
	if err := x.e.uploadRefs(context.Background(), refs, missingAll(plain)); err != nil {
		t.Fatal(err)
	}
	x.checkStored(t, plain)
	x.download(t, plain)
	if x.singles("PUT") != 150 || x.singles("GET") != 150 || x.e.API.Bundles() {
		t.Fatalf("requests: %d PUT, %d GET", x.singles("PUT"), x.singles("GET"))
	}
}

// refuseSome takes every third blob out of an upload bundle and says so.
func (x *xfer) refuseSome(w http.ResponseWriter, body []byte) (refused int) {
	var out []map[string]string
	x.ms.mu.Lock()
	defer x.ms.mu.Unlock()
	for i := 0; len(body) >= 36; i++ {
		id, n := hex.EncodeToString(body[:32]), binary.BigEndian.Uint32(body[32:])
		status := "stored"
		if i%3 == 0 {
			status = "refused"
			refused++
		} else {
			x.ms.blobs[id] = body[36 : 36+n]
		}
		out, body = append(out, map[string]string{"id": id, "status": status}), body[36+n:]
	}
	json.NewEncoder(w).Encode(map[string]any{"results": out})
	return refused
}

func TestUploadOfRefusedBlobs(t *testing.T) {
	x := newXfer(t, true)
	refused := 0
	x.hook = func(w http.ResponseWriter, r *http.Request, body []byte, _ int) bool {
		if r.URL.Path != "/api/blobs/put" {
			return false
		}
		n := x.refuseSome(w, body)
		x.mu.Lock()
		refused += n
		x.mu.Unlock()
		return true
	}
	refs, plain := chunks(t, x.keys, 150)
	if err := x.e.uploadRefs(context.Background(), refs, missingAll(plain)); err != nil {
		t.Fatal(err)
	}
	x.checkStored(t, plain)
	if refused == 0 || x.singles("PUT") != refused {
		t.Fatalf("%d refused, %d sent alone", refused, x.singles("PUT"))
	}
}

func TestTransfersSurviveOneFailure(t *testing.T) {
	x := newXfer(t, true)
	x.hook = func(w http.ResponseWriter, r *http.Request, body []byte, nth int) bool {
		switch {
		case r.URL.Path == "/api/blobs/put" && nth == 2:
			w.WriteHeader(503)
			return true
		case r.URL.Path == "/api/blobs/get" && nth == 2: // the answer stops after the first blob
			var in struct{ IDs []string }
			json.Unmarshal(body, &in)
			x.ms.mu.Lock()
			defer x.ms.mu.Unlock()
			b := x.ms.blobs[in.IDs[0]]
			id, _ := hex.DecodeString(in.IDs[0])
			w.Write(append(binary.BigEndian.AppendUint32(id, uint32(len(b))), b...))
			w.Write(id)
			return true
		}
		return false
	}
	refs, plain := chunks(t, x.keys, 150)
	if err := x.e.uploadRefs(context.Background(), refs, missingAll(plain)); err != nil {
		t.Fatal(err)
	}
	x.checkStored(t, plain)
	if n := x.singles("PUT"); n == 0 || n > api.MaxBundle {
		t.Fatalf("%d sent alone", n)
	}
	x.download(t, plain)
	if n := x.singles("GET"); n == 0 || n >= api.MaxBundle {
		t.Fatalf("%d fetched alone", n)
	}
}

func TestDownloadAsksAgainForDamagedAndReportsMissing(t *testing.T) {
	x := newXfer(t, true)
	refs, plain := chunks(t, x.keys, 20)
	if err := x.e.uploadRefs(context.Background(), refs, missingAll(plain)); err != nil {
		t.Fatal(err)
	}
	bad := refs[5].ID
	x.hook = func(w http.ResponseWriter, r *http.Request, body []byte, _ int) bool {
		if r.URL.Path != "/api/blobs/get" {
			return false
		}
		var in struct{ IDs []string }
		json.Unmarshal(body, &in)
		x.ms.mu.Lock()
		defer x.ms.mu.Unlock()
		for _, s := range in.IDs {
			b := x.ms.blobs[s]
			if s == bad {
				b = []byte("damaged on the way")
			}
			id, _ := hex.DecodeString(s)
			w.Write(append(binary.BigEndian.AppendUint32(id, uint32(len(b))), b...))
		}
		return true
	}
	x.download(t, plain)
	if x.singles("GET") != 1 {
		t.Fatalf("%d fetched alone", x.singles("GET"))
	}
	x.hook = nil
	gone := x.keys.BlobID([]byte("never uploaded"))
	err := x.e.fetchBlobs(context.Background(), []string{refs[0].ID, gone})
	var ae *api.APIError
	if !errors.As(err, &ae) || ae.Status != 404 {
		t.Fatalf("a missing blob: %v", err)
	}
}

func TestSealRefRefusesChangedContent(t *testing.T) {
	x := newXfer(t, true)
	refs, plain := chunks(t, x.keys, 3)
	ct, err := x.e.sealRef(refs[1])
	if err != nil {
		t.Fatal(err)
	}
	if pt, err := x.keys.OpenBlob(refs[1].ID, ct); err != nil || string(pt) != plain[refs[1].ID] {
		t.Fatal(err)
	}
	if err := os.WriteFile(refs[1].Path, bytes.Repeat([]byte("z"), 1000), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := x.e.sealRef(refs[1]); err == nil || errors.Is(err, errStaleIndex) {
		t.Fatalf("changed staged file: %v", err)
	}
	reused := refs[1]
	reused.Reused = true
	if _, err := x.e.sealRef(reused); !errors.Is(err, errStaleIndex) {
		t.Fatalf("changed file behind the index: %v", err)
	}
	if err := x.e.uploadRefs(context.Background(), refs, missingAll(plain)); err == nil {
		t.Fatal("uploaded content that does not match its id")
	}
	if len(x.ms.blobs) != 0 {
		t.Fatalf("%d blobs stored", len(x.ms.blobs))
	}
}
