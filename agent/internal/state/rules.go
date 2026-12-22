package state

import (
	"slices"
	"strings"
)

// HadRules are the rules entries of a layer (DESIGN section 70) that this copy has really had: uploaded from here or
// written here. A base can name more: versions up to 0.11.0-b.7 carried such entries without writing them.
func (s *State) HadRules(key_, layer string) ([]string, error) {
	m, err := s.loadKV("bases.json")
	return strings.FieldsFunc(m["rules|"+key(key_, layer)], func(r rune) bool { return r == '\n' }), err
}

// AddHadRules records rel.
func (s *State) AddHadRules(key_, layer, rel string) error {
	had, err := s.HadRules(key_, layer)
	if err != nil || slices.Contains(had, rel) {
		return err
	}
	return s.updateKV("bases.json", func(m kv) { m["rules|"+key(key_, layer)] = strings.Join(append(had, rel), "\n") })
}

// ClearHadRules forgets the record, as on a copy that last synced with an older version.
func (s *State) ClearHadRules(key_, layer string) error {
	return s.updateKV("bases.json", func(m kv) { delete(m, "rules|"+key(key_, layer)) })
}
