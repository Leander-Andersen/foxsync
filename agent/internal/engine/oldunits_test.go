package engine

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// asOlderAgent rewrites the head's conflict list as an agent up to 0.11.0-b.7 leaves it: without the units.
func asOlderAgent(t *testing.T, r addonRig) {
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
