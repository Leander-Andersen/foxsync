package state

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"

	"foxsync/internal/fsutil"
)

// ChangeStamp remembers, for one value that differs from the synced base, a hash of the value and when this computer
// first saw it with that content (DESIGN section 50.4). Unchanged content keeps its time, so a browser that rewrites
// prefs.js on every start does not make old changes look new.
type ChangeStamp struct {
	Hash string `json:"h"`
	At   int64  `json:"at"`
}

func (s *State) changeTimesPath(key string) string {
	h := sha256.Sum256([]byte(key))
	return s.dataPath("changetimes", hex.EncodeToString(h[:8])+".json")
}

// LoadChangeTimes returns the stamps of one linked profile (key = Mapping.Key()) and whether the file existed.
func (s *State) LoadChangeTimes(key string) (map[string]ChangeStamp, bool) {
	out := map[string]ChangeStamp{}
	b, err := os.ReadFile(s.changeTimesPath(key))
	if err != nil {
		return out, false
	}
	_ = json.Unmarshal(b, &out)
	return out, true
}

// DropChangeTimes forgets the stamps of a profile that is no longer linked.
func (s *State) DropChangeTimes(key string) { _ = os.Remove(s.changeTimesPath(key)) }

func (s *State) SaveChangeTimes(key string, v map[string]ChangeStamp) error {
	if err := s.ensure(); err != nil {
		return err
	}
	p := s.changeTimesPath(key)
	if err := fsutil.MkdirPrivate(filepath.Dir(p)); err != nil {
		return err
	}
	b, _ := json.Marshal(v)
	return fsutil.WriteFileAtomic(p, b, 0o600)
}
