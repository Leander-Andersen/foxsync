package state

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"foxsync/internal/fsutil"
)

// StoreRecord is what this computer keeps about one linked profile's extensions from a store (design 112).
type StoreRecord struct {
	Shared   map[string]string `json:"shared,omitempty"`   // what the synced profile has: id -> kind
	Seen     map[string]string `json:"seen,omitempty"`     // what was installed here when this computer was last in step
	Received map[string]int64  `json:"received,omitempty"` // ids foxsync wrote a file for: when (Unix seconds)
	Off      bool              `json:"off,omitempty"`      // the person wants the list only
	Theme    string            `json:"theme,omitempty"`    // the one theme foxsync ever set up here
}

func (s *State) storePath(key string) string {
	return s.dataPath("store", foldedPrefix(key)+".json")
}

// StoreRecord reads the record of a mapping (an empty one when there is none).
func (s *State) StoreRecord(key string) (StoreRecord, error) {
	var r StoreRecord
	b, err := os.ReadFile(s.storePath(key))
	if errors.Is(err, fs.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	return r, json.Unmarshal(b, &r)
}

// SetStoreRecord writes it.
func (s *State) SetStoreRecord(key string, r StoreRecord) error {
	if err := s.ensure(); err != nil {
		return err
	}
	p := s.storePath(key)
	if err := fsutil.MkdirPrivate(filepath.Dir(p)); err != nil {
		return err
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(p, b, 0o600)
}

// AnyStoreInstall says whether foxsync ever set up an install from a store on this computer.
func (s *State) AnyStoreInstall() bool {
	ents, _ := os.ReadDir(s.dataPath("store"))
	for _, e := range ents {
		var r StoreRecord
		if b, err := os.ReadFile(s.dataPath("store", e.Name())); err == nil && json.Unmarshal(b, &r) == nil && len(r.Received) > 0 {
			return true
		}
	}
	return false
}
