package engine

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"foxsync/internal/snapshot"
)

// asOlderAgent rewrites the head's conflict list as an agent up to 0.11.0-b.7 leaves it: without the units.
func asOlderAgent(t *testing.T, r addonRig) {
	t.Helper()
	olderList(t, r, func(string) bool { return true })
}

// olderList leaves only the entries keep names, without their units.
func olderList(t *testing.T, r addonRig, keep func(key string) bool) {
	t.Helper()
	e, err := r.b.scoped(r.ctx, r.mb.LogicalID)
	if err != nil {
		t.Fatal(err)
	}
	head, err := e.API.Head(r.ctx, r.mb.LogicalID, "common")
	if err != nil {
		t.Fatal(err)
	}
	_, _, man, err := e.LoadHeadManifest(r.ctx, r.mb.LogicalID, "common", head)
	if err != nil {
		t.Fatal(err)
	}
	man.Conflicts = slices.DeleteFunc(man.Conflicts, func(c snapshot.ConflictEntry) bool { return !keep(c.Key) })
	for i := range man.Conflicts {
		man.Conflicts[i].Unit = nil
	}
	if _, err := e.commitManifest(r.ctx, r.mb.LogicalID, "common", head, man); err != nil {
		t.Fatal(err)
	}
}

// Both computers saved the database with the same blob 1, so an older agent recorded the database alone. Using the other
// side is right only while blob 1 can still be found.
func TestOtherSideOfAnOlderAgentsConflict(t *testing.T) {
	for _, c := range []struct {
		name  string
		later []int // blobs of what B saves after the conflict (nil: nothing)
		swap  bool
	}{{"blob still in use", nil, true}, {"one more blob in use", []int{1, 3}, true}, {"blob gone", []int{3}, false}} {
		t.Run(c.name, func(t *testing.T) {
			r := newAddonRig(t)
			dir := func(dev string) string { return filepath.Dir(r.db(dev)) + "/1.files/" }
			blobs := func(dev string) (out []string) {
				es, _ := os.ReadDir(r.path(dev, dir(dev)))
				for _, e := range es {
					out = append(out, e.Name())
				}
				return out
			}
			r.save("A", "saved-on-A", 1)
			time.Sleep(1100 * time.Millisecond) // B's is the newer one
			r.save("B", "saved-on-B", 1)
			r.sync("A")
			r.sync("B")
			asOlderAgent(t, r)
			if c.later != nil {
				r.sync("B")
				if !slices.Contains(c.later, 1) {
					_ = os.Remove(r.path("B", dir("B")+"1"))
				}
				wrPW(t, r.path("B", ""), dir("B")+"3", "a later blob")
				r.save("B", "saved-later-on-B", c.later...)
			}
			r.sync("B")
			list, err := r.b.Conflicts(r.ctx, r.mb.LogicalID)
			if err != nil || len(list) != 1 || !strings.HasSuffix(list[0].Key, "idb/1.sqlite") {
				t.Fatalf("set-up: %v %+v", err, list)
			}
			if list[0].CanSwap != c.swap || (list[0].Note == incompleteOther) == c.swap {
				t.Errorf("can use the other side: %v (%q), want %v", list[0].CanSwap, list[0].Note, c.swap)
			}
			_, err = r.b.ResolveConflicts(r.ctx, r.mb.LogicalID, "common", list[0].Snapshot, map[string]string{list[0].ID: "keep_other"})
			if (err == nil) != c.swap {
				t.Fatal("keep other:", err)
			}
			r.sync("A")
			want, files := "saved-on-A", []string{"1"}
			if !c.swap {
				want, files = "saved-later-on-B", []string{"3"}
			}
			for _, dev := range []string{"A", "B"} {
				if r.saved(dev) != want || !slices.Equal(blobs(dev), files) {
					t.Errorf("%s holds %q with %v, want %q with %v", dev, r.saved(dev), blobs(dev), want, files)
				}
			}
			if !c.swap { // the way out still works
				list, _ = r.b.Conflicts(r.ctx, r.mb.LogicalID)
				if _, err := r.b.ResolveConflicts(r.ctx, r.mb.LogicalID, "common", list[0].Snapshot, map[string]string{list[0].ID: "keep_current"}); err != nil {
					t.Fatal(err)
				}
			}
			if list, _ = r.b.Conflicts(r.ctx, r.mb.LogicalID); len(list) != 0 {
				t.Errorf("still listed: %+v", list)
			}
		})
	}
}

// A blob no entry names counts as the other side's only while it is the one both sides had: an add-on that makes its
// database anew counts its blobs from 1 again. A blob whose database was decided by itself is no side of its own.
func TestOtherSideWithABlobOfTheSameNumber(t *testing.T) {
	r := newAddonRig(t)
	blob := func(dev, id, text string) {
		wrPW(t, r.path(dev, ""), filepath.Dir(r.db(dev))+"/1.files/"+id, text)
	}
	refused := func(what, end string) {
		t.Helper()
		list, err := r.b.Conflicts(r.ctx, r.mb.LogicalID)
		if err != nil || len(list) != 1 {
			t.Fatalf("%s: %v %+v", what, err, list)
		}
		if !strings.HasSuffix(list[0].Key, end) || list[0].CanSwap || list[0].Note != incompleteOther {
			t.Errorf("%s: %s, can use the other side: %v (%q)", what, list[0].Key, list[0].CanSwap, list[0].Note)
		}
		if _, err := r.b.ResolveConflicts(r.ctx, r.mb.LogicalID, "common", list[0].Snapshot, map[string]string{list[0].ID: "keep_other"}); err == nil {
			t.Errorf("%s: the other side was used", what)
		}
		if _, err := r.b.ResolveConflicts(r.ctx, r.mb.LogicalID, "common", list[0].Snapshot, map[string]string{list[0].ID: "keep_current"}); err != nil {
			t.Fatal(what, err)
		}
	}
	r.save("A", "saved-on-A", 1)
	time.Sleep(1100 * time.Millisecond) // B's is the newer one
	r.save("B", "saved-on-B", 1)
	r.sync("A")
	r.sync("B")
	asOlderAgent(t, r)
	r.sync("B")
	time.Sleep(1100 * time.Millisecond)
	blob("B", "1", "another picture")
	r.save("B", "made-anew-on-B", 1)
	r.sync("B")
	refused("made anew", "idb/1.sqlite")

	r.sync("A")
	r.sync("B")
	r.save("A", "again-on-A", 1, 2)
	blob("A", "2", "A's second")
	time.Sleep(1100 * time.Millisecond)
	r.save("B", "again-on-B", 1, 2)
	blob("B", "2", "B's second")
	r.sync("A")
	r.sync("B")
	asOlderAgent(t, r)
	olderList(t, r, func(key string) bool { return strings.HasSuffix(key, ".files/2") })
	r.sync("B")
	refused("the blob alone", "idb/1.files/2")
}
