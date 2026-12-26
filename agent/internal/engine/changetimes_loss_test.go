package engine

import (
	"os"
	"testing"
	"time"
)

// The change-time state is lost between a resolution and the next merge (reinstall, relink). The browser keeps
// rewriting prefs.js, so the stale value would be dated "now" and beat the older resolution.
func TestLostChangeTimesDoNotLetStaleValueBeatDecision(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"keep_current", "keep_other"} {
		t.Run(action, func(t *testing.T) {
			r := newStickRig(t)
			// B's stale value is the older one for keep_current; for keep_other the swap puts A's older value back.
			aAge, bAge, want := 100*time.Second, 200*time.Second, "from-A"
			if action == "keep_other" {
				aAge, bAge = 200*time.Second, 100*time.Second
			}
			setK(t, r.ma, "from-A", aAge)
			if _, err := r.a.pushStaged(r.ctx, r.ma, nil, nil); err != nil {
				t.Fatal(err)
			}
			setK(t, r.mb, "from-B", bAge)
			release := holdProfileOpen(t, r.mb.Path)
			defer release()
			if res, err := r.b.pushStaged(r.ctx, r.mb, nil, nil); err != nil || res[0].Status != StMerged {
				t.Fatalf("want a merge, got %+v %v", res, err)
			}
			r.b.St.DropFoldedAll(r.mb.Key())
			r.resolve(t, r.a, action)
			if got := r.headPref(t); got != want {
				t.Fatalf("head k=%q want %q", got, want)
			}
			// state loss, and the browser rewrites prefs.js (same content, new mtime)
			r.b.St.DropChangeTimes(r.mb.Key())
			time.Sleep(2100 * time.Millisecond) // the rewrite must be dated after the decision
			now := time.Now().Add(-time.Second)
			_ = os.Chtimes(r.mb.Path+"/prefs.js", now, now)
			for i := 0; i < 2; i++ {
				if out := r.b.syncProfile(r.ctx, r.mb); out.Err != nil {
					t.Fatal(out.Err)
				}
				if got := r.headPref(t); got != want {
					t.Fatalf("round %d: stale value won, head k=%q want %q", i+1, got, want)
				}
				if n := len(r.open(t, r.b)); n != 0 {
					t.Fatalf("round %d: %d conflicts open", i+1, n)
				}
			}
		})
	}
}
