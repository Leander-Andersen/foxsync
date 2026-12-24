package engine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"foxsync/internal/api"
	"foxsync/internal/crypt"
	"foxsync/internal/state"
)

// A computer the server refuses commits from (426 agent_too_old, DESIGN section 58) still receives the layers it has no
// local changes in: reads and pulls carry on for them, the refusal is reported after.
func TestTooOldComputerStillRestoresLayersWithoutLocalChanges(t *testing.T) {
	t.Parallel()
	ctx, b, mb, refuse, _ := tooOldRig(t)
	refuse.Store(true)
	out := b.syncProfile(ctx, mb)
	if !api.IsAgentTooOld(out.Err) {
		t.Fatalf("want the too-old refusal, got %v", out.Err)
	}
	got, _ := os.ReadFile(filepath.Join(mb.Path, "waterfox-blocker", "list.json"))
	if string(got) != `{"v":2}` {
		t.Errorf("the layer without local changes was not restored: %q", got)
	}
	if kb, _ := os.ReadFile(filepath.Join(mb.Path, "prefs.js")); !strings.Contains(string(kb), "changed-here") {
		t.Errorf("the local change must stay untouched: %s", kb)
	}
}

// The browser writes during every try, so the layer is not applied in this round: the refusal is still its error.
func TestTooOldIsStillReportedWhenTheProfileKeptChanging(t *testing.T) {
	t.Parallel()
	ctx, b, mb, refuse, before := tooOldRig(t)
	n := 0
	before.Store(func(r *http.Request) {
		if r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/head") {
			n++
			writePrefs(t, mb, `"k", "changed-here"`, `"b.pref", "`+strings.Repeat("x", n)+`"`)
		}
	})
	refuse.Store(true)
	out := b.syncProfile(ctx, mb)
	before.Store(func(*http.Request) {})
	if !strings.Contains(out.Note, "not applied yet") {
		t.Fatalf("set-up: %v %q", out.Err, out.Note)
	}
	if !api.IsAgentTooOld(out.Err) {
		t.Fatalf("want the too-old refusal, got %v", out.Err)
	}
}

// tooOldRig: B has a local change in the common layer and none in the native one, which A moved on. refuse makes the
// server refuse commits; before runs ahead of every request.
func tooOldRig(t *testing.T) (context.Context, *Engine, state.Mapping, *atomic.Bool, *atomic.Value) {
	t.Helper()
	mk, _ := crypt.NewMasterKey()
	keys, _ := crypt.DeriveKeys(mk)
	ms := &memServer{heads: map[string]string{}, snaps: map[string]map[string]any{}, blobs: map[string][]byte{}}
	inner := ms.handler(t)
	refuse, before := &atomic.Bool{}, &atomic.Value{}
	var one sync.Mutex // requests come side by side
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f, ok := before.Load().(func(*http.Request)); ok {
			one.Lock()
			f(r)
			one.Unlock()
		}
		if refuse.Load() && r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/commits") {
			w.WriteHeader(426)
			_, _ = w.Write([]byte(`{"error":"agent_too_old","min_version":"0.11.0"}`))
			return
		}
		inner.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	ctx := context.Background()
	a, ma := newDevice(t, srv, keys, "A")
	b, mb := newDevice(t, srv, keys, "B")
	put := func(dir, v string) {
		p := filepath.Join(dir, "waterfox-blocker", "list.json")
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(v), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writePrefs(t, ma, `"k", "orig"`)
	put(ma.Path, `{"v":1}`)
	if _, err := a.pushStaged(ctx, ma, nil, nil); err != nil {
		t.Fatal(err)
	}
	writePrefs(t, mb, `"k", "orig"`)
	put(mb.Path, `{"v":1}`)
	for _, l := range layersOf(ma) {
		s, _ := a.St.Base(ma.Key(), l.Name)
		if s == "" {
			t.Fatalf("layer %s has no snapshot", l.Name)
		}
		_ = b.St.SetBase(mb.Key(), l.Name, s)
	}
	put(ma.Path, `{"v":2}`) // the native layer moves on another computer
	if _, err := a.pushStaged(ctx, ma, nil, nil); err != nil {
		t.Fatal(err)
	}
	writePrefs(t, mb, `"k", "changed-here"`) // the common layer has a local change B cannot upload
	return ctx, b, mb, refuse, before
}
