package engine

import (
	"encoding/json"
	"slices"

	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

// Blocking rules this copy never had (DESIGN section 70). A base can name an add-on's rules that were never written
// here: 0.11.0-b.7 carried the entry on without applying it. Such an entry is not what this copy stands on: its own old
// file is then no newer change, and the merge decides (newest file, listed as a conflict).

// noteRules records the rules of this profile's staged files that man holds as well: this copy has really had them.
func (e *Engine) noteRules(m state.Mapping, layer string, st *snapshot.Staged, local, man *snapshot.Manifest) {
	for rel := range local.Files {
		key := "f:" + rel
		if _, ok := snapshot.RulesID(rel); ok && st.Files[rel] != nil && snapshot.SamePart(key, local.Part(key), man.Part(key)) {
			if err := e.St.AddHadRules(m.Key(), layer, rel); err != nil {
				e.warnf("cannot remember which blocking rules %s has: %v", m.Path, err)
			}
		}
	}
}

// unreceivedRules adds to had, as "had nothing", every rules file of this profile that differs from a base entry this
// copy never had. A profile without the file is left out: there the base's entry is carried, and the next apply writes it.
func (e *Engine) unreceivedRules(m state.Mapping, st *snapshot.Staged, layer string, man, baseM *snapshot.Manifest, had *receivedParts) {
	known, err := e.St.HadRules(m.Key(), layer)
	if err != nil {
		e.warnf("cannot read which blocking rules %s has: %v", m.Path, err) // then differences are kept as conflicts
	}
	for rel := range baseM.Files {
		key := "f:" + rel
		if _, ok := snapshot.RulesID(rel); !ok || st.Files[rel] == nil || slices.Contains(known, rel) {
			continue
		}
		if _, ok := had.parts[key]; ok || snapshot.SamePart(key, man.Part(key), baseM.Part(key)) {
			continue
		}
		if had.parts == nil {
			had.parts = map[string]json.RawMessage{}
		}
		had.parts[key] = snapshot.NoEntry
	}
}
