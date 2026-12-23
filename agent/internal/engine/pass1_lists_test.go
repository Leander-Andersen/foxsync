package engine

import (
	"encoding/json"
	"testing"
	"time"

	"foxsync/internal/snapshot"
)

// reopenedHead sets up a head whose open list holds an entry the owner already decided (re-opened by an old agent with
// Kept flipped) and returns the stick rig.
func reopenedHead(t *testing.T) *stickRig {
	t.Helper()
	r := newStickRig(t)
	setK(t, r.ma, "from-A", 100*time.Second)
	if _, err := r.a.pushStaged(r.ctx, r.ma, nil, nil); err != nil {
		t.Fatal(err)
	}
	setK(t, r.mb, "from-B", 200*time.Second)
	release := holdProfileOpen(t, r.mb.Path)
	if res, err := r.b.pushStaged(r.ctx, r.mb, nil, nil); err != nil || res[0].Status != StMerged {
		t.Fatalf("want a merge, got %+v %v", res, err)
	}
	release()
	r.resolve(t, r.a, "keep_current")
	_, _, man, _ := r.a.LoadHeadManifest(r.ctx, r.ma.LogicalID, "common", r.head())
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
	return r
}

func headOpenCount(t *testing.T, r *stickRig) int {
	t.Helper()
	_, _, man, err := r.a.LoadHeadManifest(r.ctx, r.ma.LogicalID, "common", r.head())
	if err != nil {
		t.Fatal(err)
	}
	return len(man.Conflicts)
}

// The page and the badge hide an entry whose decision is in the same manifest, so a head an old agent re-opened stops
// showing "Needs you" without any commit.
func TestReopenedHeadHiddenInListAndBadge(t *testing.T) {
	t.Parallel()
	r := reopenedHead(t)
	if n := headOpenCount(t, r); n != 1 {
		t.Fatalf("setup: head lists %d open", n)
	}
	if n := len(r.open(t, r.a)); n != 0 {
		t.Errorf("Conflicts lists %d decided entries", n)
	}
	_, _, man, _ := r.a.LoadHeadManifest(r.ctx, r.ma.LogicalID, "common", r.head())
	if n := len(needsYou(man, nil)); n != 0 {
		t.Errorf("needsYou counts %d decided entries", n)
	}
}

// A plain fast-forward push (no 409) drops decided entries from the open list it carries.
func TestFastForwardPushHealsReopenedHead(t *testing.T) {
	t.Parallel()
	r := reopenedHead(t)
	if _, err := r.a.PullProfile(r.ctx, r.ma); err != nil {
		t.Fatal(err)
	}
	if _, err := r.a.RestoreProfile(r.ctx, r.ma, RestoreOpts{}); err != nil {
		t.Fatal(err)
	}
	writePrefs(t, r.ma, `"k", "`+diskK(t, r.ma)+`"`, `"shared.pref", "2"`)
	res, err := r.a.pushStaged(r.ctx, r.ma, nil, nil)
	if err != nil || res[0].Status != StPushed {
		t.Fatalf("want a plain push, got %+v %v", res, err)
	}
	if n := headOpenCount(t, r); n != 0 {
		t.Errorf("the pushed head still lists %d open entries the owner decided", n)
	}
}

// An old-agent head lists the same conflict twice (Kept and At differ). Resolving the one shown closes the twin too.
func TestResolveClosesTwinEntries(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	setK(t, r.ma, "from-A", 100*time.Second)
	if _, err := r.a.pushStaged(r.ctx, r.ma, nil, nil); err != nil {
		t.Fatal(err)
	}
	setK(t, r.mb, "from-B", 200*time.Second)
	release := holdProfileOpen(t, r.mb.Path)
	if res, err := r.b.pushStaged(r.ctx, r.mb, nil, nil); err != nil || res[0].Status != StMerged {
		t.Fatalf("want a merge, got %+v %v", res, err)
	}
	release()
	_, _, man, _ := r.a.LoadHeadManifest(r.ctx, r.ma.LogicalID, "common", r.head())
	twin := man.Conflicts[0]
	if twin.Kept == "local" {
		twin.Kept = "remote"
	} else {
		twin.Kept = "local"
	}
	twin.At++
	man.Conflicts = append(man.Conflicts, twin)
	if _, err := r.a.commitManifest(r.ctx, r.ma.LogicalID, "common", r.head(), man); err != nil {
		t.Fatal(err)
	}
	cv := r.open(t, r.a)
	if len(cv) != 1 {
		t.Fatalf("a twin must be listed once, got %d", len(cv))
	}
	if _, err := r.a.ResolveConflicts(r.ctx, r.ma.LogicalID, "common", cv[0].Snapshot, map[string]string{cv[0].ID: "keep_current"}); err != nil {
		t.Fatal(err)
	}
	if n := headOpenCount(t, r); n != 0 {
		t.Errorf("%d entries still open in the head right after resolving", n)
	}
	if n := len(r.open(t, r.a)); n != 0 {
		t.Errorf("%d still listed right after resolving", n)
	}
}

// adoptIdentical judges decisions like the merge does (same identity, and a local decision the head lacks).
func TestAdoptIdenticalUsesMergeListIdentity(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	setK(t, r.ma, "from-A", 100*time.Second)
	if _, err := r.a.pushStaged(r.ctx, r.ma, nil, nil); err != nil {
		t.Fatal(err)
	}
	l := layersOf(r.ma)[0]
	_, rraw, rm, err := r.a.LoadHeadManifest(r.ctx, r.ma.LogicalID, l.Name, r.ms.heads[r.ma.LogicalID+"/"+l.Name])
	if err != nil {
		t.Fatal(err)
	}
	head := r.ms.heads[r.ma.LogicalID+"/"+l.Name]
	try := func(local *snapshot.Manifest) bool {
		_, ok, err := r.a.adoptIdentical(r.ctx, r.ma, l, head, rraw, local)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	same := *rm
	if !try(&same) {
		t.Fatal("identical content with identical lists must be adopted")
	}
	// a local decision the head does not list
	dec := snapshot.ConflictEntry{Kind: "pref", Key: "p", Kept: "local", Other: json.RawMessage(`{"a":1}`), Resolved: 5}
	withDec := *rm
	withDec.Decided = []snapshot.ConflictEntry{dec}
	if try(&withDec) {
		t.Error("a local decision the head lacks was adopted away")
	}
}
