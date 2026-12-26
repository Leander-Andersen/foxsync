package state

import (
	"encoding/json"
	"os"
	"path/filepath"

	"foxsync/internal/fsutil"
)

// SelfChange is what a layer remembers about add-on data and files that were the only difference round after round
// (DESIGN section 80). Losing it costs one upload too many, never one too few.
type SelfChange struct {
	Items  []string `json:"items"`           // the only differences of the last such rounds, sorted
	Count  int      `json:"count"`           // how many committing rounds in a row had exactly these
	SentAt int64    `json:"sent_at"`         // unix milliseconds of their last upload
	Until  int64    `json:"until,omitempty"` // a change of them waits until then (0: nothing waits)
}

func (s *State) selfChangePath(key, layer string) string {
	return s.dataPath("selfchange", foldedPrefix(key)+"-"+layer+".json")
}

// SelfChanges returns the records of (mapping key, layer), one per set of items, the last sent first.
func (s *State) SelfChanges(key, layer string) (c []SelfChange) {
	b, err := os.ReadFile(s.selfChangePath(key, layer))
	if err != nil || json.Unmarshal(b, &c) != nil {
		return nil
	}
	return c
}

func (s *State) SetSelfChanges(key, layer string, c []SelfChange) error {
	if err := s.ensure(); err != nil {
		return err
	}
	p := s.selfChangePath(key, layer)
	if err := fsutil.MkdirPrivate(filepath.Dir(p)); err != nil {
		return err
	}
	b, _ := json.Marshal(c)
	return fsutil.WriteFileAtomic(p, b, 0o600)
}

// DropSelfChangeAll forgets the records of every layer of a mapping (it is no longer linked).
func (s *State) DropSelfChangeAll(key string) {
	ms, _ := filepath.Glob(s.dataPath("selfchange", foldedPrefix(key)+"-*.json"))
	for _, p := range ms {
		_ = os.Remove(p)
	}
}
