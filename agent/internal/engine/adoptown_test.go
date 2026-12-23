package engine

import (
	"os"
	"testing"
	"time"
)

// The resolving computer's base is its own plain push; its browser is open. The next push 409s on its own resolve commit,
// ownChain says "all mine", adoptOwn commits the local manifest (old conflict list, old values) over the resolution.
func TestPushAfterOwnResolveMergesInsteadOfAdopting(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"keep_current", "keep_other"} {
		t.Run(action, func(t *testing.T) {
			r := newStickRig(t)
			setK(t, r.ma, "from-A", 100*time.Second)
			if _, err := r.a.pushStaged(r.ctx, r.ma, nil, nil); err != nil {
				t.Fatal(err)
			}
			setK(t, r.mb, "from-B", 200*time.Second)
			// B closed: merges and applies; its base is the merge M listing the conflict
			if res, err := r.b.pushStaged(r.ctx, r.mb, nil, nil); err != nil || res[0].Status != StMerged {
				t.Fatalf("want merge, got %+v %v", res, err)
			}
			if out := r.b.syncProfile(r.ctx, r.mb); out.Err != nil {
				t.Fatal(out.Err)
			}
			// B opens its browser and changes something unrelated: plain push P (carries the open entry)
			release := holdProfileOpen(t, r.mb.Path)
			defer release()
			writePrefs(t, r.mb, `"k", "from-A"`, `"shared.pref", "1"`, `"other", "x1"`)
			if res, err := r.b.pushStaged(r.ctx, r.mb, nil, nil); err != nil || res[0].Status != StPushed {
				t.Fatalf("want plain push, got %+v %v", res, err)
			}
			r.resolve(t, r.b, action) // owner resolves on B, browser open
			want := r.headPref(t)
			// another unrelated change while still open, then the daemon's push
			writePrefs(t, r.mb, `"k", "from-A"`, `"shared.pref", "1"`, `"other", "x2"`)
			res, err := r.b.pushStaged(r.ctx, r.mb, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("push after resolve: %+v", res[0].Status+" "+res[0].Detail)
			if n := len(r.open(t, r.a)); n != 0 {
				t.Errorf("resolved conflict is open again on A (and every computer): %d", n)
			}
			if got := r.headPref(t); got != want {
				t.Errorf("resolution value reverted: head k=%q, want %q", got, want)
			}
		})
	}
}

// One computer, two local copies of one synced profile (Firefox and Waterfox variants). Both push the common layer
// with the same device id: ownChain treats the other copy's push as "mine" and adoptOwn overwrites it unmerged.
func TestTwoVariantsOfOneDeviceMergeTheCommonLayer(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	mw := r.ma
	mw.Path = r.ma.Path + "-wf"
	mw.Family = "waterfox"
	if err := os.MkdirAll(mw.Path, 0o700); err != nil {
		t.Fatal(err)
	}
	r.a.Cfg.Mappings = append(r.a.Cfg.Mappings, mw)
	s1, _ := r.a.St.Base(r.ma.Key(), "common")
	writePrefs(t, mw, `"k", "orig"`, `"shared.pref", "1"`)
	_ = r.a.St.SetBase(mw.Key(), "common", s1)
	// the Waterfox copy changes a pref and pushes
	writePrefs(t, mw, `"k", "orig"`, `"shared.pref", "1"`, `"from.waterfox", "yes"`)
	if res, err := r.a.pushStaged(r.ctx, mw, nil, nil); err != nil {
		t.Fatal(err)
	} else {
		t.Logf("waterfox: %s", res[0].Status)
	}
	// the Firefox copy (base still s1) changes another pref and pushes
	writePrefs(t, r.ma, `"k", "orig"`, `"shared.pref", "1"`, `"from.firefox", "yes"`)
	res, err := r.a.pushStaged(r.ctx, r.ma, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("firefox: %s %s", res[0].Status, res[0].Detail)
	_, _, man, err := r.b.LoadHeadManifest(r.ctx, r.ma.LogicalID, "common", r.head())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := man.Prefs["from.waterfox"]; !ok {
		t.Errorf("the Waterfox copy's change was dropped from the head: %v", man.Prefs)
	}
}

// "Make current" of an old version, then the same computer's next push (local change, base = the replaced head):
// adoptOwn commits the local state over the make-current commit unmerged.
func TestMakeCurrentIsNotUndoneByTheOwnNextPush(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	s1 := r.head()
	setK(t, r.ma, "from-A", 100*time.Second)
	if _, err := r.a.pushStaged(r.ctx, r.ma, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := r.a.MakeCurrent(r.ctx, r.ma.LogicalID, "common", s1); err != nil {
		t.Fatal(err)
	}
	if got := r.headPref(t); got != "orig" {
		t.Fatalf("make current: k=%q", got)
	}
	release := holdProfileOpen(t, r.ma.Path)
	defer release()
	writePrefs(t, r.ma, `"k", "from-A"`, `"shared.pref", "1"`, `"other", "x"`)
	res, err := r.a.pushStaged(r.ctx, r.ma, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("push: %s %s", res[0].Status, res[0].Detail)
	if got := r.headPref(t); got != "orig" {
		t.Errorf("make current undone by the same computer's next push: k=%q", got)
	}
}

// "Make current" of a version that listed a conflict the owner resolved later brings it back as open (lists copied from
// the old snapshot, decided markers of the head dropped).
func TestMakeCurrentKeepsDecisionsOfTheHead(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	setK(t, r.ma, "from-A", 100*time.Second)
	if _, err := r.a.pushStaged(r.ctx, r.ma, nil, nil); err != nil {
		t.Fatal(err)
	}
	setK(t, r.mb, "from-B", 200*time.Second)
	if _, err := r.b.pushStaged(r.ctx, r.mb, nil, nil); err != nil {
		t.Fatal(err)
	}
	m := r.head()
	r.resolve(t, r.a, "keep_current")
	if _, err := r.a.MakeCurrent(r.ctx, r.ma.LogicalID, "common", m); err != nil {
		t.Fatal(err)
	}
	if n := len(r.open(t, r.a)); n != 0 {
		t.Errorf("make current re-opened %d resolved conflict(s)", n)
	}
}

// A look push commits over the head (changed_at["look"], the head's decided list); the same computer's next push, with
// its base still behind that commit, must merge with it and not put its own older state on top.
func TestLookPushIsNotUndoneByTheOwnNextPush(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	setK(t, r.ma, "from-A", 100*time.Second)
	if _, err := r.a.pushStaged(r.ctx, r.ma, nil, nil); err != nil {
		t.Fatal(err)
	}
	setK(t, r.mb, "from-B", 200*time.Second)
	if res, err := r.b.pushStaged(r.ctx, r.mb, nil, nil); err != nil || res[0].Status != StMerged {
		t.Fatalf("want a merge, got %+v %v", res, err)
	}
	if out := r.b.SyncProfile(r.ctx, r.mb); out.Err != nil {
		t.Fatal(out.Err)
	}
	release := holdProfileOpen(t, r.mb.Path)
	defer release()
	keepKSet(t, r.mb, "x0")
	if res, err := r.b.pushStaged(r.ctx, r.mb, nil, nil); err != nil || res[0].Status != StPushed {
		t.Fatalf("want a plain push, got %+v %v", res, err)
	}
	r.resolve(t, r.b, "keep_current")
	if err := r.b.St.SetPendingLook(r.mb.Key(), `{"avatar":"av-b","theme_id":"b@example.org"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := r.b.PushLook(r.ctx, r.mb); err != nil {
		t.Fatal(err)
	}
	keepKSet(t, r.mb, "x1")
	if _, err := r.b.pushStaged(r.ctx, r.mb, nil, nil); err != nil {
		t.Fatal(err)
	}
	man := headMan(t, r)
	if man.Look == nil || man.Look.Avatar != "av-b" || man.ChangedAt["look"] == 0 {
		t.Fatalf("the look push was undone: look=%+v changed_at=%v", man.Look, man.ChangedAt)
	}
	if len(man.Decided) == 0 || len(man.Conflicts) != 0 {
		t.Fatalf("the decisions were lost: decided=%d open=%d", len(man.Decided), len(man.Conflicts))
	}
	if n := len(r.open(t, r.a)); n != 0 {
		t.Fatalf("a resolved conflict is open again: %d", n)
	}
}

// This computer's bases are lost (state wiped) and the head is its own earlier push: a push with a changed pref is no
// conflict: the push merges on the head (nothing of another computer is in it) and the local state wins what it
// changed, but it is a merge, not a commit over the head.
func TestLostStateWithOwnHeadMergesOnTheHead(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	writePrefs(t, r.ma, `"k", "orig"`, `"shared.pref", "1"`)
	if _, err := r.a.pushStaged(r.ctx, r.ma, nil, nil); err != nil {
		t.Fatal(err)
	}
	_ = r.a.St.SetBase(r.ma.Key(), "common", "") // the state is lost
	writePrefs(t, r.ma, `"k", "orig"`, `"shared.pref", "1"`, `"edit.after.loss", "yes"`)
	res, err := r.a.pushStaged(r.ctx, r.ma, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Status == StConflict {
		t.Fatalf("a lost state with an own head must not be a conflict: %+v", res[0])
	}
	_, _, man, err := r.b.LoadHeadManifest(r.ctx, r.ma.LogicalID, "common", r.head())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := man.Prefs["edit.after.loss"]; !ok {
		t.Fatalf("the edit is missing: %v", man.Prefs)
	}
}
