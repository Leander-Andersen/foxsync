package state

// Received is the sealed record of what a copy last really had of the paths an apply left alone (DESIGN section 60). It
// is kept in the same file as the base, so the one cannot be lost without the other.
func (s *State) Received(key_, layer string) (string, error) {
	m, err := s.loadKV("bases.json")
	return m[receivedKey(key_, layer)], err
}

// SetReceived stores the record; "" removes it.
func (s *State) SetReceived(key_, layer, v string) error {
	return s.updateKV("bases.json", func(m kv) {
		if v == "" {
			delete(m, receivedKey(key_, layer))
			return
		}
		m[receivedKey(key_, layer)] = v
	})
}

func receivedKey(k, layer string) string { return "received|" + key(k, layer) }
