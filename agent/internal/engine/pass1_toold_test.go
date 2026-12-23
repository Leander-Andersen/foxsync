package engine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"foxsync/internal/api"
	"foxsync/internal/crypt"
)

// A computer the server refuses commits from (426 agent_too_old, DESIGN section 58) still receives the layers it has no
// local changes in: reads and pulls carry on for them, the refusal is reported after.
func TestTooOldComputerStillRestoresLayersWithoutLocalChanges(t *testing.T) {
	t.Parallel()
	mk, _ := crypt.NewMasterKey()
	keys, _ := crypt.DeriveKeys(mk)
	ms := &memServer{heads: map[string]string{}, snaps: map[string]map[string]any{}, blobs: map[string][]byte{}}
	inner := ms.handler(t)
	var refuse atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if refuse.Load() && r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/commits") {
			w.WriteHeader(426)
			_, _ = w.Write([]byte(`{"error":"agent_too_old","min_version":"0.11.0"}`))
			return
		}
		inner.ServeHTTP(w, r)
	}))
	defer srv.Close()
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
