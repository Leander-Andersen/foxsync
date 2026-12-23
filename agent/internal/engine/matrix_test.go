package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"foxsync/internal/state"
)

// The conflict lifecycle matrix (DESIGN 56): two computers make a conflict, the owner resolves it on one of them, and the
// daemon keeps syncing both for a few rounds, with browsers open or closed. Every round asserts that no open entry is
// in the head, that the head holds the resolved value, and (after the browsers close) that the disks do too.

type mxBase string

const (
	mxOwnPlain mxBase = "own-plain-push"    // the resolver's base is its own plain push that lists the entry
	mxFolded   mxBase = "folded-merge"      // the resolver merged while its browser was open: folded base
	mxOther    mxBase = "other-computer-sn" // the resolver's base is a snapshot another computer pushed
)

type mxOther2 string

const (
	mxOtherClosed mxOther2 = "other-closed"
	mxOtherOpen   mxOther2 = "other-open"
	mxOtherNoFold mxOther2 = "other-open-nofold"
)

// writeBoth rewrites prefs.js keeping the current k of the disk and setting the unrelated pref.
func keepKSet(t *testing.T, m state.Mapping, extra string) {
	keepKSetPref(t, m, "other", extra)
}

func keepKSetPref(t *testing.T, m state.Mapping, name, extra string) {
	t.Helper()
	// keep every pref the disk has (a missing one would be a deletion, a conflict of its own), set one unrelated pref
	var lines []string
	prefix := `user_pref("` + name + `", `
	done := false
	for _, l := range strings.Split(strings.TrimSpace(prefsText(t, m)), "\n") {
		l = strings.TrimSuffix(strings.TrimPrefix(l, "user_pref("), ");")
		if strings.HasPrefix("user_pref("+l, prefix) {
			l, done = `"`+name+`", "`+extra+`"`, true
		}
		lines = append(lines, l)
	}
	if !done {
		lines = append(lines, `"`+name+`", "`+extra+`"`)
	}
	writePrefs(t, m, lines...)
	at := time.Now().Add(-time.Hour) // old file: an unrelated edit must never decide the key k
	_ = os.Chtimes(filepath.Join(m.Path, "prefs.js"), at, at)
}

func TestResolvedConflictMatrix(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"keep_current", "keep_other"} {
		for _, base := range []mxBase{mxOwnPlain, mxFolded, mxOther} {
			for _, resolverOpen := range []bool{false, true} {
				for _, oth := range []mxOther2{mxOtherClosed, mxOtherOpen, mxOtherNoFold} {
					for _, edits := range []bool{false, true} {
						name := fmt.Sprintf("%s/%s/resolver-open=%v/%s/other-edits=%v", action, base, resolverOpen, oth, edits)
						t.Run(name, func(t *testing.T) { t.Parallel(); runMatrixPref(t, action, base, resolverOpen, oth, edits) })
					}
				}
			}
		}
	}
}

func runMatrixPref(t *testing.T, action string, base mxBase, resolverOpen bool, oth mxOther2, otherEdits bool) {
	r := newStickRig(t)
	// A (the other computer) is the newer edit, so its value wins the merge; B (the resolver) lost
	setK(t, r.ma, "from-A", 100*time.Second)
	if _, err := r.a.pushStaged(r.ctx, r.ma, nil, nil); err != nil {
		t.Fatal(err)
	}
	setK(t, r.mb, "from-B", 200*time.Second)
	var releaseB, releaseA func()
	defer func() {
		if releaseB != nil {
			releaseB()
		}
		if releaseA != nil {
			releaseA()
		}
	}()
	if base == mxFolded {
		releaseB = holdProfileOpen(t, r.mb.Path)
	}
	if res, err := r.b.pushStaged(r.ctx, r.mb, nil, nil); err != nil || res[0].Status != StMerged {
		t.Fatalf("want a merge, got %+v %v", res, err)
	}
	if base != mxFolded {
		if out := r.b.SyncProfile(r.ctx, r.mb); out.Err != nil {
			t.Fatal(out.Err)
		}
	}
	switch base {
	case mxOwnPlain: // B opens its browser, changes something unrelated: plain push listing the entry
		releaseB = holdProfileOpen(t, r.mb.Path)
		keepKSet(t, r.mb, "x0")
		if res, err := r.b.pushStaged(r.ctx, r.mb, nil, nil); err != nil || res[0].Status != StPushed {
			t.Fatalf("want a plain push, got %+v %v", res, err)
		}
	case mxOther: // A syncs the merge, pushes an unrelated change on top; B pulls it (closed), then opens
		if out := r.a.SyncProfile(r.ctx, r.ma); out.Err != nil {
			t.Fatal(out.Err)
		}
		keepKSetPref(t, r.ma, "other.a", "from-A-edit")
		if res, err := r.a.pushStaged(r.ctx, r.ma, nil, nil); err != nil || res[0].Status != StPushed {
			t.Fatalf("want A's plain push, got %+v %v", res, err)
		}
		if out := r.b.SyncProfile(r.ctx, r.mb); out.Err != nil {
			t.Fatal(out.Err)
		}
		releaseB = holdProfileOpen(t, r.mb.Path)
	}
	if !resolverOpen && releaseB != nil {
		releaseB()
		releaseB = nil
	}
	if oth != mxOtherClosed {
		releaseA = holdProfileOpen(t, r.ma.Path)
		if oth == mxOtherNoFold {
			r.a.St.DropFoldedAll(r.ma.Key())
		}
	}
	if n := len(r.open(t, r.b)); n != 1 {
		t.Fatalf("want one open conflict before resolving, got %d", n)
	}
	r.resolve(t, r.b, action)
	want := map[string]string{"keep_current": "from-A", "keep_other": "from-B"}[action]
	if got := r.headPref(t); got != want {
		t.Fatalf("after resolving: head k=%q, want %q", got, want)
	}
	check := func(round string) {
		t.Helper()
		if n := len(r.open(t, r.a)) + len(r.open(t, r.b)); n != 0 {
			t.Fatalf("%s: a resolved conflict is open again (%d): A %+v B %+v", round, n, r.open(t, r.a), r.open(t, r.b))
		}
		if got := r.headPref(t); got != want {
			t.Fatalf("%s: head k=%q, want %q", round, got, want)
		}
	}
	for i := 0; i < 3; i++ {
		round := fmt.Sprintf("round %d", i+1)
		keepKSet(t, r.mb, fmt.Sprintf("b%d", i))
		if out := r.b.SyncProfile(r.ctx, r.mb); out.Err != nil {
			t.Fatalf("%s: B: %v", round, out.Err)
		}
		if otherEdits {
			keepKSetPref(t, r.ma, "other.a", fmt.Sprintf("a%d", i))
		}
		if out := r.a.SyncProfile(r.ctx, r.ma); out.Err != nil {
			t.Fatalf("%s: A: %v", round, out.Err)
		}
		check(round)
	}
	// nothing changed on either disk: nothing is committed (two quiet rounds settle the last merge)
	for i := 0; i < 2; i++ {
		_ = r.b.SyncProfile(r.ctx, r.mb)
		_ = r.a.SyncProfile(r.ctx, r.ma)
	}
	before := r.head()
	_ = r.b.SyncProfile(r.ctx, r.mb)
	_ = r.a.SyncProfile(r.ctx, r.ma)
	if after := r.head(); after != before {
		t.Fatalf("quiet round committed %s (head was %s)", after, before)
	}
	check("quiet")
	// the browsers close: both disks take the resolved value
	if releaseB != nil {
		releaseB()
	}
	if releaseA != nil {
		releaseA()
	}
	for i := 0; i < 2; i++ {
		if out := r.b.SyncProfile(r.ctx, r.mb); out.Err != nil {
			t.Fatal(out.Err)
		}
		if out := r.a.SyncProfile(r.ctx, r.ma); out.Err != nil {
			t.Fatal(out.Err)
		}
	}
	check("after close")
	if got := diskK(t, r.mb); got != want {
		t.Fatalf("resolver's disk k=%q, want %q", got, want)
	}
	if got := diskK(t, r.ma); got != want {
		t.Fatalf("other computer's disk k=%q, want %q", got, want)
	}
}
