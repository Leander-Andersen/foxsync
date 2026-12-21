package engine

import (
	"testing"
	"time"
)

// Delete-vs-change: A deletes k, B (open) changed k. The owner picks "Use other side" (the deletion). B, whose folded
// state is gone, merges again: "a deletion never beats a modification" brings k back and re-opens the conflict.
func TestDeleteVsChangeDecisionSurvivesLostFoldedState(t *testing.T) {
	for _, drop := range []bool{false, true} {
		r := newStickRig(t)
		writePrefs(t, r.ma, `"shared.pref", "1"`)
		if _, err := r.a.pushStaged(r.ctx, r.ma, nil); err != nil {
			t.Fatal(err)
		}
		setK(t, r.mb, "from-B", 50*time.Second)
		release := holdProfileOpen(t, r.mb.Path)
		if res, err := r.b.pushStaged(r.ctx, r.mb, nil); err != nil || res[0].Status != StMerged {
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
