package engine

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"foxsync/internal/crypt"
	"foxsync/internal/state"
)

// stickRig: two computers A and B on one account, both synced to snapshot s1 (k = "orig").
type stickRig struct {
	ctx    context.Context
	ms     *memServer
	a, b   *Engine
	ma, mb state.Mapping
}

func newStickRig(t *testing.T) *stickRig {
	t.Helper()
	mk, _ := crypt.NewMasterKey()
	keys, err := crypt.DeriveKeys(mk)
	if err != nil {
		t.Fatal(err)
	}
	ms := &memServer{heads: map[string]string{}, snaps: map[string]map[string]any{}, blobs: map[string][]byte{}}
	srv := httptest.NewServer(ms.handler(t))
	t.Cleanup(srv.Close)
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
	return r
}

// setK writes the pref k on a device and dates the file (age ago), so "newest wins" is deterministic.
func setK(t *testing.T, m state.Mapping, v string, age time.Duration) {
	t.Helper()
	writePrefs(t, m, `"k", "`+v+`"`, `"shared.pref", "1"`)
	at := time.Now().Add(-age)
	if err := os.Chtimes(filepath.Join(m.Path, "prefs.js"), at, at); err != nil {
		t.Fatal(err)
	}
}

func (r *stickRig) head() string { return r.ms.heads[r.ma.LogicalID+"/common"] }

// headPref reads pref k of the server's head.
func (r *stickRig) headPref(t *testing.T) string {
	t.Helper()
	_, _, man, err := r.b.LoadHeadManifest(r.ctx, r.ma.LogicalID, "common", r.head())
	if err != nil {
		t.Fatal(err)
	}
	s, _ := man.Prefs["k"].(string)
	return s
}

// open lists the conflicts that still count (hidden decisions are not listed).
func (r *stickRig) open(t *testing.T, e *Engine) []ConflictView {
	t.Helper()
	cv, err := e.Conflicts(r.ctx, r.ma.LogicalID)
	if err != nil {
		t.Fatal(err)
	}
	return cv
}

func (r *stickRig) resolve(t *testing.T, e *Engine, action string) {
	t.Helper()
	cv := r.open(t, e)
	if len(cv) != 1 {
		t.Fatalf("want one conflict to resolve, got %d", len(cv))
	}
	if _, err := e.ResolveConflicts(r.ctx, r.ma.LogicalID, "common", cv[0].Snapshot, map[string]string{cv[0].ID: action}); err != nil {
		t.Fatal(err)
	}
	if n := len(r.open(t, e)); n != 0 {
		t.Fatalf("%d conflicts listed right after resolving", n)
	}
}

func diskK(t *testing.T, m state.Mapping) string {
	t.Helper()
	for _, l := range strings.Split(prefsText(t, m), "\n") {
		if strings.HasPrefix(l, `user_pref("k", `) {
			return strings.Trim(strings.TrimSuffix(strings.TrimPrefix(l, `user_pref("k", `), ");"), `"`)
		}
	}
	return ""
}

// Another computer resolves a conflict while B's browser is open. B keeps staging its old losing value every round; the
// resolved conflict must not come back, and once the browser closes B takes the resolved value.
func TestResolvedConflictStaysResolvedWhileOtherBrowserOpen(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, action string
		noFold       bool          // forget the folded base: only the hidden decision protects
		aAge, bAge   time.Duration // the older file loses
		want         string        // the value after resolving
	}{
		{"keep current: A newer wins, B's value lost", "keep_current", false, 100 * time.Second, 200 * time.Second, "from-A"},
		{"use other side: B newer wins, swap puts A back", "keep_other", false, 200 * time.Second, 100 * time.Second, "from-A"},
		{"keep current, no folded base", "keep_current", true, 100 * time.Second, 200 * time.Second, "from-A"},
		{"use other side, no folded base", "keep_other", true, 200 * time.Second, 100 * time.Second, "from-A"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newStickRig(t)
			setK(t, r.ma, "from-A", tc.aAge)
			if _, err := r.a.pushStaged(r.ctx, r.ma, nil, nil); err != nil {
				t.Fatal(err)
			}
			setK(t, r.mb, "from-B", tc.bAge)
			release := holdProfileOpen(t, r.mb.Path)
			defer release()
			res, err := r.b.pushStaged(r.ctx, r.mb, nil, nil)
			if err != nil || res[0].Status != StMerged {
				t.Fatalf("want a merge, got %+v %v", res, err)
			}
			if tc.noFold {
				r.b.St.DropFoldedAll(r.mb.Key())
			}
			if n := len(r.open(t, r.b)); n != 1 {
				t.Fatalf("want one recorded conflict, got %d", n)
			}
			r.resolve(t, r.a, tc.action)
			if got := r.headPref(t); got != tc.want {
				t.Fatalf("after resolving the head has k=%q, want %q", got, tc.want)
			}
			// B's browser is still open, its disk still has its own value: sync twice
			for i := 0; i < 2; i++ {
				out := r.b.syncProfile(r.ctx, r.mb)
				if out.Err != nil {
					t.Fatal(out.Err)
				}
				if n := len(r.open(t, r.b)); n != 0 {
					t.Fatalf("round %d with the browser open: the resolved conflict came back (%d)", i+1, n)
				}
				if got := r.headPref(t); got != tc.want {
					t.Fatalf("round %d: head has k=%q, want %q", i+1, got, tc.want)
				}
			}
			if diskK(t, r.mb) != "from-B" {
				t.Fatalf("an open browser's profile must not be written, has %q", diskK(t, r.mb))
			}
			// the browser closes: B takes the resolved value, still no conflict
			release()
			for i := 0; i < 2; i++ {
				if out := r.b.syncProfile(r.ctx, r.mb); out.Err != nil {
					t.Fatal(out.Err)
				}
			}
			if got := diskK(t, r.mb); got != tc.want {
				t.Fatalf("B's disk has k=%q after the browser closed, want %q", got, tc.want)
			}
			if n := len(r.open(t, r.b)); n != 0 {
				t.Fatalf("the conflict came back after the browser closed (%d)", n)
			}
			if got := r.headPref(t); got != tc.want {
				t.Fatalf("final head k=%q, want %q", got, tc.want)
			}
		})
	}
}

// "Restart the browser" on the computer that resolved: it resolves while its own browser is open, the browser closes,
// the sync must take the resolved value instead of merging its stale one again.
func TestResolvedOnOwnOpenBrowserStaysResolvedAfterClose(t *testing.T) {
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
	r.resolve(t, r.b, "keep_current")
	release() // the restart: the browser closes
	for i := 0; i < 2; i++ {
		if out := r.b.syncProfile(r.ctx, r.mb); out.Err != nil {
			t.Fatal(out.Err)
		}
		if n := len(r.open(t, r.b)); n != 0 {
			t.Fatalf("round %d: the resolved conflict came back (%d)", i+1, n)
		}
	}
	if got := diskK(t, r.mb); got != "from-A" {
		t.Fatalf("disk k=%q, want the resolved value from-A", got)
	}
	if got := r.headPref(t); got != "from-A" {
		t.Fatalf("head k=%q", got)
	}
}
