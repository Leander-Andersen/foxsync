package state

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"

	"foxsync/internal/fsutil"
)

// Folded is the record of a local manifest that was merged into the server's history while the profile stayed in use
// (DESIGN section 55). The device's base stays at Base until the merged state is on disk, so the next rounds compare the
// unchanged local files with L (Sealed) instead of with the old base: nothing the merge already decided is decided again.
type Folded struct {
	Base     string `json:"base"`     // the base snapshot the record was made against
	Snapshot string `json:"snapshot"` // the snapshot L was folded into (the merge result, or the head that already had it)
	BlobID   string `json:"blob_id"`
	Sealed   []byte `json:"sealed"` // L's manifest, sealed with the profile key like a cached blob
}

func foldedPrefix(key string) string {
	h := sha256.Sum256([]byte(key))
	return hex.EncodeToString(h[:8])
}

func (s *State) foldedPath(key, layer string) string {
	return s.dataPath("folded", foldedPrefix(key)+"-"+layer+".json")
}

// Folded returns the record of (mapping key, layer), if any.
func (s *State) Folded(key, layer string) (*Folded, bool) {
	b, err := os.ReadFile(s.foldedPath(key, layer))
	if err != nil {
		return nil, false
	}
	var f Folded
	if json.Unmarshal(b, &f) != nil || f.Base == "" || len(f.Sealed) == 0 {
		return nil, false
	}
	return &f, true
}

func (s *State) SetFolded(key, layer string, f Folded) error {
	if err := s.ensure(); err != nil {
		return err
	}
	p := s.foldedPath(key, layer)
	if err := fsutil.MkdirPrivate(filepath.Dir(p)); err != nil {
		return err
	}
	b, _ := json.Marshal(f)
	return fsutil.WriteFileAtomic(p, b, 0o600)
}

// DropFolded forgets the record of one layer (the real base advanced).
func (s *State) DropFolded(key, layer string) { _ = os.Remove(s.foldedPath(key, layer)) }

// DropFoldedAll forgets the records of every layer of a mapping (it is no longer linked).
func (s *State) DropFoldedAll(key string) {
	ms, _ := filepath.Glob(s.dataPath("folded", foldedPrefix(key)+"-*.json"))
	for _, p := range ms {
		_ = os.Remove(p)
	}
}
