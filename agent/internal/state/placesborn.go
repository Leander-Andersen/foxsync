package state

// PlacesBorn is when the places.sqlite of a copy was made, as last looked at (DESIGN section 86). It is kept in the same
// file as the base, so the one cannot be lost without the other.
func (s *State) PlacesBorn(pid string) (string, error) {
	m, err := s.loadKV("bases.json")
	return m["placesborn|"+pid], err
}

func (s *State) SetPlacesBorn(pid, v string) error {
	return s.updateKV("bases.json", func(m kv) { m["placesborn|"+pid] = v })
}
