package merge

import (
	"foxsync/internal/places"
	"foxsync/internal/snapshot"
)

// Carry prepares a locally built manifest for a normal (fast-forward) commit on top of base: the
// audit trail of conflicts and the bookmark tombstones live only in committed manifests, so they
// are carried forward, and bookmarks that vanished since base get a tombstone.
func Carry(man, base *snapshot.Manifest, now int64) {
	if base == nil {
		return
	}
	man.Decided = append([]snapshot.ConflictEntry(nil), base.Decided...)
	// a fast-forward push also heals an old head: entries the owner decided and twins do not stay open
	man.Conflicts = DropDecided(base.Conflicts, base.Decided)
	if man.Bookmarks == nil {
		return
	}
	tomb := map[string]int64{}
	if base.Bookmarks != nil {
		for g, t := range base.Bookmarks.Tombstones {
			tomb[g] = t
		}
		for g := range base.Bookmarks.Nodes {
			if _, live := man.Bookmarks.Nodes[g]; !live && !places.RootGUIDs[g] {
				if _, had := tomb[g]; !had {
					tomb[g] = now * 1_000_000
				}
			}
		}
	}
	for g := range tomb {
		if _, live := man.Bookmarks.Nodes[g]; live {
			delete(tomb, g)
		}
	}
	if len(tomb) == 0 {
		tomb = nil
	}
	// do not mutate a tree shared with the staged copy
	t := *man.Bookmarks
	t.Tombstones = tomb
	man.Bookmarks = &t
}
