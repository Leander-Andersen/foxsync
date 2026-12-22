package engine

import (
	"encoding/json"
	"testing"
	"time"

	"foxsync/internal/snapshot"
)

// The badge counts exactly what the list shows under "Needs you", including entries that cannot be swapped, and not
// auto-resolved ones or decisions.
func TestBadgeCountEqualsNeedsYouList(t *testing.T) {
	t.Parallel()
	r := newStickRig(t)
	_, _, man, err := r.a.LoadHeadManifest(r.ctx, r.ma.LogicalID, "common", r.head())
	if err != nil {
		t.Fatal(err)
	}
	man.Conflicts = []snapshot.ConflictEntry{
		{Kind: "pref", Key: "k", Kept: "local", Other: json.RawMessage(`"x"`), At: 1},                                                // needs you
		{Kind: "extension-file", Key: "abc.xpi", Kept: "local", Other: json.RawMessage(`null`), At: 2},                               // cannot be swapped, still listed
		{Kind: "pref", Key: "auto", Kept: "local", Other: json.RawMessage(`"y"`), At: 3, Auto: true, Rule: "pref"},                   // history
		{Kind: "pref", Key: "dec", Kept: "local", Other: json.RawMessage(`"z"`), At: 4, Resolved: 9, ResolvedAction: "keep_current"}, // decision
	}
	if _, err := r.a.commitManifest(r.ctx, r.ma.LogicalID, "common", r.head(), man); err != nil {
		t.Fatal(err)
	}
	list := 0
	cv, err := r.a.Conflicts(r.ctx, r.ma.LogicalID)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cv {
		if !c.Auto {
			list++
		}
	}
	badge, ok := r.a.conflictsOf(r.ctx, r.ma.LogicalID, "common", r.head())
	if !ok || badge != list || list != 2 {
		t.Fatalf("badge %d (ok=%v), list needs-you %d, want both 2", badge, ok, list)
	}
	_ = time.Second
}
