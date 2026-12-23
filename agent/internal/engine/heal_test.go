package engine

import (
	"testing"
	"time"
)

// A head that lists a decided conflict as open again (an older agent wrote it) must be healed by the next merge even
// when the merged content equals the head: the entry is closed in a new commit, and a second run commits nothing.
func TestMergeHealsReopenedDecidedEntryInHead(t *testing.T) {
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
	r.resolve(t, r.a, "keep_current")
	// an older agent re-opens the decided entry in the head, keeping the decision marker
	_, _, man, err := r.a.LoadHeadManifest(r.ctx, r.ma.LogicalID, "common", r.head())
	if err != nil || len(man.Decided) != 1 {
		t.Fatalf("setup: %v %+v", err, man.Decided)
	}
	re := man.Decided[0]
	re.Resolved, re.ResolvedAction = 0, ""
	if re.Kept == "local" {
		re.Kept = "remote"
	} else {
		re.Kept = "local"
	}
	man.Conflicts = append(man.Conflicts, re)
	if _, err := r.a.commitManifest(r.ctx, r.ma.LogicalID, "common", r.head(), man); err != nil {
		t.Fatal(err)
	}
	if n := headOpenCount(t, r); n != 1 { // the page hides it already, so count the head's own list
		t.Fatalf("setup: want the entry open in the head, got %d", n)
	}
	// B merges (its change agrees with the head: the content stays equal) against the head with the entry re-opened
	s1, _ := r.b.St.Base(r.mb.Key(), "common")
	local := *man
	local.Conflicts, local.Decided = nil, nil
	merge1 := func() string {
		id, err := (&ThreeWay{Attempts: 2}).Resolve(r.ctx, r.b, Conflict{ProfileID: r.mb.LogicalID, Layer: "common", Base: s1, RemoteHead: r.head(), Local: &local})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	before := r.head()
	if id := merge1(); id == before {
		t.Fatal("the merge committed nothing: the re-opened entry stays in the head")
	}
	if n := headOpenCount(t, r); n != 0 {
		t.Fatalf("the merge left the decided entry open in the head (%d)", n)
	}
	h := r.head()
	if id := merge1(); id != h || r.head() != h {
		t.Fatal("a second run with nothing to change committed again")
	}
}
