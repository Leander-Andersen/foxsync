package engine

import (
	"strings"
	"testing"
	"time"
)

// The server hands out an older, genuine manifest under the id of the base: what was removed since would come back and
// what was added would look deleted. It is refused (DESIGN section 84).
func TestBaseWithAnotherManifestIsRefused(t *testing.T) {
	r := newStickRig(t)
	first := r.head()
	setK(t, r.ma, "new", time.Minute)
	if o := r.a.syncProfile(r.ctx, r.ma); o.Err != nil {
		t.Fatal(o.Err)
	}
	now := r.head()
	if first == now {
		t.Fatal("the change was not sent")
	}
	if _, _, _, err := r.a.LoadManifest(r.ctx, r.ma.LogicalID, "common", now); err != nil {
		t.Fatal(err)
	}
	r.ms.snaps[now]["manifest_blob"] = r.ms.snaps[first]["manifest_blob"]
	_, _, _, err := r.a.LoadManifest(r.ctx, r.ma.LogicalID, "common", now)
	if err == nil || !strings.Contains(err.Error(), "another manifest") {
		t.Fatalf("an older manifest was accepted as the base: %v", err)
	}
	if snapshotUnreadable(err) {
		t.Fatal("a refused base must stop the sync, not count as lost")
	}
}
