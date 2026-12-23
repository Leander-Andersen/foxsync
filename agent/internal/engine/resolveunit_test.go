package engine

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Both computers wrote an add-on's database, each with its own blob files. "Use the other side", picked for the database
// alone, must leave that side's database with that side's files: one blob too many and the browser cannot save again.
func TestUsingTheOtherSideSwapsTheWholeStorageUnit(t *testing.T) {
	r := newAddonRig(t)
	write := func(dev string, id string) {
		dir := filepath.Dir(r.db(dev)) + "/1.files/"
		_ = os.Remove(r.path(dev, dir+"1"))
		wrPW(t, r.path(dev, ""), dir+id, "blob of "+dev)
		r.save(dev, "saved-on-"+dev, int(id[0]-'0'))
	}
	files := func(dev string) (out []string) {
		es, _ := os.ReadDir(r.path(dev, filepath.Dir(r.db(dev))+"/1.files"))
		for _, e := range es {
			if !e.IsDir() {
				out = append(out, e.Name())
			}
		}
		return out
	}
	write("A", "2")
	time.Sleep(1100 * time.Millisecond) // B's is the newer one
	write("B", "3")
	r.sync("A")
	r.sync("B")
	cv, err := r.b.Conflicts(r.ctx, r.mb.LogicalID)
	if err != nil {
		t.Fatal(err)
	}
	pick := ""
	for _, c := range cv {
		if strings.HasSuffix(c.Key, "idb/1.sqlite") {
			pick = c.ID
		}
	}
	if pick == "" || r.saved("B") != "saved-on-B" || !slices.Equal(files("B"), []string{"3"}) {
		t.Fatalf("set-up: %+v, B holds %q and %v", cv, r.saved("B"), files("B"))
	}
	if _, err := r.b.ResolveConflicts(r.ctx, r.mb.LogicalID, "common", cv[0].Snapshot, map[string]string{pick: "keep_other"}); err != nil {
		t.Fatal(err)
	}
	r.sync("A")
	for _, dev := range []string{"A", "B"} {
		if r.saved(dev) != "saved-on-A" || !slices.Equal(files(dev), []string{"2"}) {
			t.Errorf("%s holds %q with blob files %v, want saved-on-A with [2]", dev, r.saved(dev), files(dev))
		}
	}
}
