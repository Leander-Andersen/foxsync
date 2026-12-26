package engine

import (
	"encoding/json"
	"testing"
	"time"
)

// Delete-vs-change: A deletes k, B (open) changed k. The owner picks "Use other side" (the deletion). B, whose folded
// state is gone, merges again: "a deletion never beats a modification" brings k back and re-opens the conflict.
func TestDeleteVsChangeDecisionSurvivesLostFoldedState(t *testing.T) {
	t.Parallel()
	for _, drop := range []bool{false, true} {
		r := newStickRig(t)
		writePrefs(t, r.ma, `"shared.pref", "1"`)
		if _, err := r.a.pushStaged(r.ctx, r.ma, nil, nil); err != nil {
			t.Fatal(err)
		}
		setK(t, r.mb, "from-B", 50*time.Second)
		release := holdProfileOpen(t, r.mb.Path)
		if res, err := r.b.pushStaged(r.ctx, r.mb, nil, nil); err != nil || res[0].Status != StMerged {
			t.Fatalf("want a merge, got %+v %v", res, err)
		}
		t.Logf("head k after merge: %q", r.headPref(t))
		cv := r.open(t, r.a)
		if len(cv) != 1 {
			t.Fatalf("want 1 conflict, got %d", len(cv))
		}
		if _, err := r.a.ResolveConflicts(r.ctx, r.ma.LogicalID, "common", cv[0].Snapshot, map[string]string{cv[0].ID: "keep_other"}); err != nil {
			t.Fatal(err)
		}
		want := r.headPref(t)
		t.Logf("after keep_other head k=%q", want)
		if drop {
			r.b.St.DropFoldedAll(r.mb.Key())
		}
		for i := 0; i < 2; i++ {
			if out := r.b.syncProfile(r.ctx, r.mb); out.Err != nil {
				t.Fatal(out.Err)
			}
			if got := r.headPref(t); got != want {
				t.Errorf("drop=%v round %d: decision reverted, head k=%q want %q", drop, i, got, want)
			}
			if n := len(r.open(t, r.a)); n != 0 {
				t.Errorf("drop=%v round %d: %d open", drop, i, n)
			}
		}
		release()
	}
}

// Make current that brings back a value the owner had decided to delete is a new decision: the old decision must not
// stay, or a stale computer's deletion of the value would win silently afterwards.
func TestMakeCurrentRestoringADecidedLoserDropsTheDecision(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	writePrefs(t, r.ma, `"shared.pref", "1"`)
	if _, err := r.a.pushStaged(r.ctx, r.ma, nil, nil); err != nil {
		t.Fatal(err)
	}
	setK(t, r.mb, "from-B", 50*time.Second)
	release := holdProfileOpen(t, r.mb.Path)
	defer release()
	if res, err := r.b.pushStaged(r.ctx, r.mb, nil, nil); err != nil || res[0].Status != StMerged {
		t.Fatalf("want a merge, got %+v %v", res, err)
	}
	withValue := r.head() // k = from-B, the conflict open
	cv := r.open(t, r.a)
	if len(cv) != 1 {
		t.Fatalf("want 1 conflict, got %d", len(cv))
	}
	if _, err := r.a.ResolveConflicts(r.ctx, r.ma.LogicalID, "common", cv[0].Snapshot, map[string]string{cv[0].ID: "keep_other"}); err != nil {
		t.Fatal(err)
	}
	if got := r.headPref(t); got != "" {
		t.Fatalf("setup: k should be deleted, got %q", got)
	}
	if n := len(headMan(t, r).Decided); n != 1 {
		t.Fatalf("setup: %d decisions", n)
	}
	if _, err := r.a.MakeCurrent(r.ctx, r.ma.LogicalID, "common", withValue); err != nil {
		t.Fatal(err)
	}
	if got := r.headPref(t); got != "from-B" {
		t.Fatalf("make current did not restore the value: %q", got)
	}
	if n := len(headMan(t, r).Decided); n != 0 {
		t.Errorf("the decision that made the restored value a loser is still listed (%d)", n)
	}
}

// Make current that brings back the value an open entry lists as its loser leaves nothing to choose: the entry goes.
func TestMakeCurrentRestoringAnOpenLoserClosesTheEntry(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	setK(t, r.ma, "from-A", 200*time.Second)
	if _, err := r.a.pushStaged(r.ctx, r.ma, nil, nil); err != nil {
		t.Fatal(err)
	}
	withA := r.head()
	setK(t, r.mb, "from-B", 100*time.Second)
	release := holdProfileOpen(t, r.mb.Path)
	defer release()
	if res, err := r.b.pushStaged(r.ctx, r.mb, nil, nil); err != nil || res[0].Status != StMerged {
		t.Fatalf("want a merge, got %+v %v", res, err)
	}
	if got := r.headPref(t); got != "from-B" || len(r.open(t, r.a)) != 1 {
		t.Fatalf("setup: k=%q open=%d", got, len(r.open(t, r.a)))
	}
	if _, err := r.a.MakeCurrent(r.ctx, r.ma.LogicalID, "common", withA); err != nil {
		t.Fatal(err)
	}
	if got := r.headPref(t); got != "from-A" {
		t.Fatalf("not restored: %q", got)
	}
	if n := len(r.open(t, r.a)); n != 0 {
		t.Errorf("%d entries still listed with identical current and other values", n)
	}
}

// An old-agent twin that only a decision hid reappears when make current drops that decision: it must go with it.
func TestMakeCurrentRestoringDoesNotReopenAHiddenTwin(t *testing.T) {
	t.Parallel()
	r := reopenedHead(t) // decided loser, re-opened twin in the open list
	_, _, man, _ := r.a.LoadHeadManifest(r.ctx, r.ma.LogicalID, "common", r.head())
	loser := man.Decided[0]
	// the version to restore holds the decided loser's value
	var v string
	_ = json.Unmarshal(loser.Other, &v)
	old := r.head()
	setK(t, r.ma, v, 0)
	_ = old
	cur := *man
	cur.Prefs = map[string]any{"k": v, "shared.pref": "1"}
	if _, err := r.a.commitManifest(r.ctx, r.ma.LogicalID, "common", r.head(), &cur); err != nil {
		t.Fatal(err)
	}
	src := r.head()
	// make current of a manifest that holds the loser value, the head's lists being the reopened ones
	if _, err := r.a.MakeCurrent(r.ctx, r.ma.LogicalID, "common", src); err != nil {
		t.Fatal(err)
	}
	if n := len(r.open(t, r.a)); n != 0 {
		t.Errorf("%d entries listed after make current restored the loser", n)
	}
}
