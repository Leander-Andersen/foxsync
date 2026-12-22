package engine

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Both computers change a pref (common layer) and a browser-only file (firefox layer), then A has one more local change
// in the browser layer that is not pushed yet.
func twoLayerRig(t *testing.T) *stickRig {
	t.Helper()
	r := newStickRig(t)
	writeXul := func(dir, v string, age time.Duration) {
		p := filepath.Join(dir, "xulstore.json")
		if err := os.WriteFile(p, []byte(v), 0o600); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-age)
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	writeXul(r.ma.Path, `{"a":"0"}`, 300*time.Second)
	if _, err := r.a.pushStaged(r.ctx, r.ma, nil); err != nil {
		t.Fatal(err)
	}
	f1, _ := r.a.St.Base(r.ma.Key(), "firefox")
	writeXul(r.mb.Path, `{"a":"0"}`, 300*time.Second)
	_ = r.b.St.SetBase(r.mb.Key(), "firefox", f1)
	setK(t, r.ma, "from-A", 100*time.Second)
	writeXul(r.ma.Path, `{"a":"A"}`, 100*time.Second)
	if _, err := r.a.pushStaged(r.ctx, r.ma, nil); err != nil {
		t.Fatal(err)
	}
	setK(t, r.mb, "from-B", 200*time.Second)
	writeXul(r.mb.Path, `{"a":"B"}`, 200*time.Second)
	if _, err := r.b.pushStaged(r.ctx, r.mb, nil); err != nil {
		t.Fatal(err)
	}
	if out := r.a.SyncProfile(r.ctx, r.ma); out.Err != nil {
		t.Fatal(out.Err)
	}
	// the browser writes something in its own layer before the owner resolves
	writeXul(r.ma.Path, `{"a":"A","later":"1"}`, 0)
	return r
}

// resolve --all: the push before resolving the common layer moves the firefox layer's head; the entries of that layer
// must still be settled.
func TestResolveAllSettlesEveryLayer(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"keep_current", "keep_other"} {
		t.Run(action, func(t *testing.T) {
			r := twoLayerRig(t)
			cs := r.open(t, r.a)
			layers := map[string]bool{}
			for _, c := range cs {
				layers[c.Layer] = true
			}
			if !layers["common"] || !layers["firefox"] {
				t.Fatalf("want conflicts in both layers, got %+v", cs)
			}
			picks := map[string]string{}
			for _, c := range cs {
				picks[c.ID] = action
			}
			res, err := r.a.ResolveAll(r.ctx, r.ma.LogicalID, cs, picks)
			if err != nil || len(res.Left) != 0 || len(res.New) != 0 {
				t.Fatalf("%+v %v", res, err)
			}
			if left := r.open(t, r.a); len(left) != 0 {
				t.Fatalf("still open: %+v", left)
			}
		})
	}
}

// Commits are refused as if another computer committed in between: a few times is carried through, forever is reported.
func TestResolveAllWhileTheHeadKeepsMoving(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		refuse  int
		settled bool
	}{{"for a while", 4, true}, {"always", 1000, false}} {
		t.Run(tc.name, func(t *testing.T) {
			r := twoLayerRig(t)
			cs := r.open(t, r.a)
			picks := map[string]string{}
			for _, c := range cs {
				picks[c.ID] = "keep_current"
			}
			// the local change is pushed before commits start to be refused
			if _, err := r.a.pushStaged(r.ctx, r.ma, nil); err != nil {
				t.Fatal(err)
			}
			refused := 0
			r.ms.fail = func(w http.ResponseWriter, req *http.Request) bool {
				if req.Method != http.MethodPost || !strings.Contains(req.URL.Path, "/layers/common/") || refused >= tc.refuse {
					return false
				}
				refused++
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"error":{"code":"head_moved","message":"moved"}}`))
				return true
			}
			res, err := r.a.ResolveAll(r.ctx, r.ma.LogicalID, cs, picks)
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range res.Left {
				if c.Layer != "common" {
					t.Errorf("the %s layer was not settled", c.Layer)
				}
			}
			if refused == 0 || (len(res.Left) == 0) != tc.settled {
				t.Fatalf("refused %d, left %+v", refused, res.Left)
			}
		})
	}
}
