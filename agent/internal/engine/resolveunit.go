package engine

import (
	"maps"
	"strings"
	"time"

	"foxsync/internal/merge"
	"foxsync/internal/snapshot"
)

// The files of a storage unit are only valid together, so "use the other side" for one of them is a decision about all of
// them (DESIGN section 72).

// unitOf names the storage unit a conflict entry belongs to, "" for any other entry.
func unitOf(c snapshot.ConflictEntry) (id, unit string) {
	if c.Kind != "extension-file" {
		return "", ""
	}
	id, rel, _ := strings.Cut(c.Key, "/")
	return id, merge.StorageUnit(rel)
}

// unitPicks extends the picks to every entry the same merge recorded for a picked entry's unit.
func unitPicks(layer string, conflicts []snapshot.ConflictEntry, picks map[string]string) map[string]string {
	type group struct {
		id, unit string
		at       int64
	}
	chosen := map[group]string{}
	for _, c := range conflicts {
		if id, unit := unitOf(c); unit != "" {
			if action, ok := picks[conflictID(layer, c)]; ok {
				chosen[group{id, unit, c.At}] = action
			}
		}
	}
	out := maps.Clone(picks)
	for _, c := range conflicts {
		id, unit := unitOf(c)
		if action, ok := chosen[group{id, unit, c.At}]; ok && unit != "" {
			out[conflictID(layer, c)] = action
		}
	}
	return out
}

// swapUnits gives every unit that was swapped exactly the other side's files, as the latest merge that was decided saw
// them. Entries of agents that did not record the unit stay as swapped file by file.
func swapUnits(man *snapshot.Manifest, decided []snapshot.ConflictEntry) {
	latest := map[[2]string]snapshot.ConflictEntry{}
	for _, c := range decided {
		id, unit := unitOf(c)
		if unit != "" && c.ResolvedAction == "keep_other" && c.Unit != nil && c.At >= latest[[2]string{id, unit}].At {
			latest[[2]string{id, unit}] = c
		}
	}
	for key, c := range latest {
		rec := man.Extensions[key[0]]
		if rec == nil {
			continue
		}
		nr := *rec
		nr.Storage = map[string]snapshot.FileEntry{}
		for k, f := range rec.Storage {
			if merge.StorageUnit(k) != key[1] {
				nr.Storage[k] = f
			}
		}
		now := time.Now().Unix()
		for k, f := range c.Unit {
			f.MTime = now // a swapped file is the newest version of it
			nr.Storage[k] = f
		}
		man.Extensions[key[0]] = &nr
	}
	for i := range decided {
		decided[i].Unit = nil // a decision only remembers the loser, it pins no content
	}
}
