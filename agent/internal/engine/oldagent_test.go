package engine

import (
	"fmt"
	"testing"
	"time"

	"foxsync/internal/snapshot"
)

// An older agent (0.10.x, b.2) rewrites the head: it drops the decided list and the fields it does not know (rule,
// parts) before committing. A computer running this version must still not open the resolved entry again, and the head
// value must stay.
func oldAgentRewrite(t *testing.T, r *stickRig, strip func(man *snapshot.Manifest)) {
	t.Helper()
	head := r.head()
	_, _, man, err := r.a.LoadHeadManifest(r.ctx, r.ma.LogicalID, "common", head)
	if err != nil {
		t.Fatal(err)
	}
	strip(man)
	if _, err := r.a.commitManifest(r.ctx, r.ma.LogicalID, "common", head, man); err != nil {
		t.Fatal(err)
	}
}

func TestOldAgentRewriteDoesNotReopenResolvedEntry(t *testing.T) {
	t.Parallel()
	strips := map[string]func(man *snapshot.Manifest){
		"drops-decided": func(man *snapshot.Manifest) { man.Decided = nil },
		"drops-rule-and-parts": func(man *snapshot.Manifest) {
			for i := range man.Conflicts {
				man.Conflicts[i].Rule, man.Conflicts[i].Parts, man.Conflicts[i].Auto = "", nil, false
			}
			for i := range man.Decided {
				man.Decided[i].Rule, man.Decided[i].Parts, man.Decided[i].Auto = "", nil, false
			}
		},
	}
	for name, strip := range strips {
		for _, action := range []string{"keep_current", "keep_other"} {
			for _, base := range []mxBase{mxOwnPlain, mxFolded} {
				t.Run(fmt.Sprintf("%s/%s/%s", name, action, base), func(t *testing.T) {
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
					if base == mxOwnPlain {
						release()
						if out := r.b.SyncProfile(r.ctx, r.mb); out.Err != nil {
							t.Fatal(out.Err)
						}
						release = holdProfileOpen(t, r.mb.Path)
						keepKSet(t, r.mb, "x0")
						if res, err := r.b.pushStaged(r.ctx, r.mb, nil, nil); err != nil || res[0].Status != StPushed {
							t.Fatalf("want a plain push, got %+v %v", res, err)
						}
					}
					r.resolve(t, r.b, action)
					want := map[string]string{"keep_current": "from-A", "keep_other": "from-B"}[action]
					oldAgentRewrite(t, r, strip)
					for i := 0; i < 3; i++ {
						keepKSet(t, r.mb, fmt.Sprintf("b%d", i))
						if out := r.b.SyncProfile(r.ctx, r.mb); out.Err != nil {
							t.Fatal(out.Err)
						}
						if out := r.a.SyncProfile(r.ctx, r.ma); out.Err != nil {
							t.Fatal(out.Err)
						}
						if n := len(r.open(t, r.b)) + len(r.open(t, r.a)); n != 0 {
							t.Fatalf("round %d: the resolved entry is open again (%d)", i+1, n)
						}
						if got := r.headPref(t); got != want {
							t.Fatalf("round %d: head k=%q, want %q", i+1, got, want)
						}
					}
					release()
					for i := 0; i < 2; i++ {
						_ = r.b.SyncProfile(r.ctx, r.mb)
						_ = r.a.SyncProfile(r.ctx, r.ma)
					}
					if got := diskK(t, r.mb); got != want {
						t.Fatalf("disk k=%q, want %q", got, want)
					}
				})
			}
		}
	}
}
