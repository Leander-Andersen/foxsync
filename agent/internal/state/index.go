package state

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
)

// IndexPath is the file index of one linked profile (key = Mapping.Key()); see snapshot.FileIndex.
func (s *State) IndexPath(key string) string {
	h := sha256.Sum256([]byte(key))
	return s.dataPath("index", hex.EncodeToString(h[:8])+".json")
}

// DropIndex forgets the file index of a profile (a missing file is fine).
func (s *State) DropIndex(key string) {
	if err := os.Remove(s.IndexPath(key)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return
	}
}
