package engine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"foxsync/internal/crypt"
)

// Make current retries on a 409 against the NEW head: a decision another computer made at the same moment must not be
// overwritten with the lists of the head read first (the entry would come back as open).
func TestMakeCurrentRetryKeepsDecisionMadeMeanwhile(t *testing.T) {
	t.Parallel()
	mk, _ := crypt.NewMasterKey()
	keys, _ := crypt.DeriveKeys(mk)
	ms := &memServer{heads: map[string]string{}, snaps: map[string]map[string]any{}, blobs: map[string][]byte{}}
	inner := ms.handler(t)
	var hook atomic.Value // func()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/commits") {
			if f, _ := hook.Swap((func())(nil)).(func()); f != nil {
				f() // another computer commits first (no lock is held here)
			}
		}
		inner.ServeHTTP(w, r)
	}))
	defer srv.Close()
	r := &stickRig{ctx: context.Background(), ms: ms}
	r.a, r.ma = newDevice(t, srv, keys, "A")
	r.b, r.mb = newDevice(t, srv, keys, "B")
	writePrefs(t, r.ma, `"k", "orig"`, `"shared.pref", "1"`)
	if _, err := r.a.pushStaged(r.ctx, r.ma, nil, nil); err != nil {
		t.Fatal(err)
	}
	s1, _ := r.a.St.Base(r.ma.Key(), "common")
	writePrefs(t, r.mb, `"k", "orig"`, `"shared.pref", "1"`)
	_ = r.b.St.SetBase(r.mb.Key(), "common", s1)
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
	if n := headOpenCount(t, r); n != 1 {
		t.Fatalf("setup: %d open", n)
	}
	src := r.head()
	hook.Store(func() {
		cv, err := r.b.Conflicts(r.ctx, r.mb.LogicalID)
		if err != nil || len(cv) != 1 {
			t.Errorf("hook: %v %d", err, len(cv))
			return
		}
		if _, err := r.b.ResolveConflicts(r.ctx, r.mb.LogicalID, "common", cv[0].Snapshot, map[string]string{cv[0].ID: "keep_current"}); err != nil {
			t.Errorf("hook resolve: %v", err)
		}
	})
	if _, err := r.a.MakeCurrent(r.ctx, r.ma.LogicalID, "common", src); err != nil {
		t.Fatal(err)
	}
	_, _, man, _ := r.a.LoadHeadManifest(r.ctx, r.ma.LogicalID, "common", r.head())
	if len(man.Conflicts) != 0 || len(man.Decided) != 1 {
		t.Errorf("the decision made meanwhile was overwritten: open=%d decided=%d", len(man.Conflicts), len(man.Decided))
	}
}
