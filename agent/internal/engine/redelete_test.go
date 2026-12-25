package engine

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"foxsync/internal/state"
)

// A deletion that meets an edit keeps the edit and lists a conflict whose other side is "deleted". Once the owner has
// answered it, a later deletion of the same setting that meets another edit is a new question and must be listed.
func TestLaterDeletionIsListedAgain(t *testing.T) {
	t.Parallel()
	for _, deleter := range []string{"A", "B"} {
		for _, deleterFirst := range []bool{true, false} {
			for _, first := range []string{"keep_current", "keep_other"} {
				name := deleter + " deletes, " + map[bool]string{true: "syncs first", false: "syncs last"}[deleterFirst] + ", " + first
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					r := newStickRig(t)
					del, delM, ed, edM := r.a, r.ma, r.b, r.mb
					if deleter == "B" {
						del, delM, ed, edM = r.b, r.mb, r.a, r.ma
					}
					sync := func(e *Engine, m state.Mapping) {
						t.Helper()
						if o := e.SyncProfile(r.ctx, m); o.Err != nil {
							t.Fatal(o.Err)
						}
					}
					settle := func() {
						t.Helper()
						for range 3 {
							sync(del, delM)
							sync(ed, edM)
						}
					}
					round := func(v, action string) {
						t.Helper()
						writePrefs(t, delM, `"shared.pref", "1"`)
						writePrefs(t, edM, `"k", "`+v+`"`, `"shared.pref", "1"`)
						if deleterFirst {
							sync(del, delM)
							sync(ed, edM)
						} else {
							sync(ed, edM)
							sync(del, delM)
						}
						settle()
						if n := len(r.open(t, r.a)); n != 1 {
							t.Fatalf("%s: %d conflicts listed, want 1", v, n)
						}
						r.resolve(t, r.a, action)
						settle()
						if n := len(r.open(t, r.a)); n != 0 {
							t.Fatalf("%s: the answered conflict came back (%d)", v, n)
						}
						want := v
						if action == "keep_other" {
							want = ""
						}
						if got, other := diskK(t, delM), diskK(t, edM); got != want || other != want {
							t.Fatalf("%s: disks %q and %q, want %q", v, got, other, want)
						}
						if want == "" { // there again for the next deletion
							writePrefs(t, edM, `"k", "back"`, `"shared.pref", "1"`)
							settle()
						}
					}
					sync(del, delM)
					sync(ed, edM)
					round("v1", first)
					round("v2", "keep_current")
					round("v3", "keep_current")
				})
			}
		}
	}
}

// The answered deletion does not come back from the computer that made it, even when it merges it again from its old
// base because the record of what it had merged is gone.
func TestAnsweredDeletionStaysAnswered(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	writePrefs(t, r.ma, `"k", "new"`, `"shared.pref", "1"`)
	if _, err := r.a.pushStaged(r.ctx, r.ma, nil, nil); err != nil {
		t.Fatal(err)
	}
	writePrefs(t, r.mb, `"shared.pref", "1"`)
	release := holdProfileOpen(t, r.mb.Path)
	defer release()
	push := func() {
		t.Helper()
		if _, err := r.b.PushProfile(r.ctx, r.mb); err != nil {
			t.Fatal(err)
		}
	}
	push()
	r.resolve(t, r.a, "keep_current")
	for range 2 {
		r.b.St.DropFoldedAll(r.mb.Key())
		push()
		if n := len(r.open(t, r.a)); n != 0 {
			t.Fatalf("the answered deletion came back (%d)", n)
		}
	}
}

// Site permissions: a removed row against a changed one, twice for the same site.
func TestLaterPermissionRemovalIsListedAgain(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	const site = `https://a.example`
	permDB(t, r.ma, perm(site, "geo", "1", "0", "100"), perm(site, "camera", "1", "0", "100"))
	joined(t, r)
	for i, v := range []string{"2", "3"} {
		permDB(t, r.mb, `DELETE FROM moz_perms WHERE type='geo'`)
		permDB(t, r.ma, `UPDATE moz_perms SET permission=`+v+`, modificationTime=`+v+`00 WHERE type='geo'`)
		// the two rounds are not made within one second: without this both leave the same bytes and time behind
		at := time.Now().Add(time.Duration(i-10) * time.Minute)
		if err := os.Chtimes(filepath.Join(r.mb.Path, "permissions.sqlite"), at, at); err != nil {
			t.Fatal(err)
		}
		syncBoth(t, r)
		syncBoth(t, r)
		cv := r.open(t, r.a)
		if len(cv) != 1 {
			t.Fatalf("round %d: %d conflicts listed, want 1", i+1, len(cv))
		}
		if _, err := r.a.ResolveConflicts(r.ctx, r.ma.LogicalID, "firefox", cv[0].Snapshot, map[string]string{cv[0].ID: "keep_current"}); err != nil {
			t.Fatal(err)
		}
		syncBoth(t, r)
		syncBoth(t, r)
		if n := len(r.open(t, r.a)); n != 0 {
			t.Fatalf("round %d: came back (%d)", i+1, n)
		}
	}
}
