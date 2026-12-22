package state

import "encoding/json"

// HadRules are the rules entries of a layer (DESIGN section 70) that this copy has really had, as they were then:
// uploaded from here or written here. A base can hold others: versions up to 0.11.0-b.7 carried such entries without
// writing them, also after a rollback to one of them.
func (s *State) HadRules(key_, layer string) (map[string]json.RawMessage, error) {
	m, err := s.loadKV("bases.json")
	had := map[string]json.RawMessage{}
	if v := m["rules|"+key(key_, layer)]; err == nil && v != "" {
		err = json.Unmarshal([]byte(v), &had)
	}
	return had, err
}

// SetHadRules replaces the record.
func (s *State) SetHadRules(key_, layer string, had map[string]json.RawMessage) error {
	b, err := json.Marshal(had)
	if err != nil {
		return err
	}
	return s.updateKV("bases.json", func(m kv) { m["rules|"+key(key_, layer)] = string(b) })
}

// ClearHadRules forgets the record, as on a copy that last synced with an older version.
func (s *State) ClearHadRules(key_, layer string) error {
	return s.updateKV("bases.json", func(m kv) { delete(m, "rules|"+key(key_, layer)) })
}
