package merge

import (
	"maps"

	"foxsync/internal/places"
	"foxsync/internal/policy"
	"foxsync/internal/snapshot"
)

// Carry prepares a locally built manifest for a normal (fast-forward) commit on top of base: the
// audit trail of conflicts and the bookmark tombstones live only in committed manifests, so they
// are carried forward, and bookmarks that vanished since base get a tombstone.
func Carry(man, base *snapshot.Manifest, now int64) {
	if base == nil {
		return
	}
	if len(man.Prefs) > 0 {
		man.Prefs = maps.Clone(man.Prefs) // shared with the staged copy
	}
	seedPrefs(man, base)
	carryRetired(man, base)
	man.Decided = append([]snapshot.ConflictEntry(nil), base.Decided...)
	// a fast-forward push also heals an old head: entries the owner decided and twins do not stay open
	man.Conflicts = dropSkipped(DropDecided(base.Conflicts, base.Decided), man)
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

// seedPrefs gives out the prefs that are only handed on (policy.SeedPref): the committer's, else what was there.
func seedPrefs(out *snapshot.Manifest, from ...*snapshot.Manifest) {
	for _, m := range from {
		if m == nil {
			continue
		}
		for name, v := range m.Prefs {
			if _, has := out.Prefs[name]; !has && policy.SeedPref(name) {
				if out.Prefs == nil {
					out.Prefs = map[string]any{}
				}
				out.Prefs[name] = v
			}
		}
	}
}

// carryRetired keeps what is stored of a Firefox setting that no longer travels: no computer takes it (its rules
// exclude it, so its own value stays), and one with older rules does not lose its value to a removal.
func carryRetired(man, base *snapshot.Manifest) {
	if man.SkipPref == nil { // not a Firefox-family layer staged here
		return
	}
	for name, v := range base.Prefs {
		if _, has := man.Prefs[name]; !has && policy.RetiredPref(name) {
			if man.Prefs == nil {
				man.Prefs = map[string]any{}
			}
			man.Prefs[name] = v
		}
	}
}

// ListsSkipped says whether base still lists a conflict about something man does not sync: that alone is worth a commit,
// which drops it.
func ListsSkipped(base, man *snapshot.Manifest) bool {
	return len(dropSkipped(base.Conflicts, man)) != len(base.Conflicts)
}

// dropSkipped leaves out the entries about prefs and files that are not synced any more.
func dropSkipped(l []snapshot.ConflictEntry, man *snapshot.Manifest) []snapshot.ConflictEntry {
	if man.SkipPref == nil && man.SkipFile == nil {
		return l
	}
	var out []snapshot.ConflictEntry
	for _, c := range l {
		skipped := c.Kind == "pref" && man.SkipPref != nil && man.SkipPref(c.Key) ||
			c.Kind == "file" && man.SkipFile != nil && man.SkipFile(c.Key)
		if !skipped {
			out = append(out, c)
		}
	}
	return out
}
