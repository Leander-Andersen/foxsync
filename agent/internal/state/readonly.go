package state

import (
	"os"
	"strings"

	"foxsync/internal/crypt"
)

// KeyringReadOnly returns the master keys on this device exactly like Keyring, but never writes: an old single
// master.key that Keyring would adopt into keyring.json (and rename) is only read here, and nothing is created.
// foxsync doctor uses it (DESIGN section 60); a missing or unreadable keyring is an error, never a repair.
func (s *State) KeyringReadOnly() (map[string]crypt.MasterKey, error) {
	ring, err := s.readKeyring()
	if err != nil {
		return nil, err
	}
	if b, err := os.ReadFile(s.dataPath("master.key")); err == nil {
		if _, ok := ring[crypt.LegacyKeyID]; !ok {
			if mk, err := crypt.DecodeRecovery(strings.TrimSpace(string(b))); err == nil {
				ring[crypt.LegacyKeyID] = mk
			}
		}
	}
	return ring, nil
}

// DataPath is the path of a file in the data directory (no file is created). Read-only callers use it to look.
func (s *State) DataPath(name ...string) string { return s.dataPath(name...) }

// FoldedModTime says when the folded record of (mapping key, layer) was written (ok false: there is none). It reads
// the file's modification time and nothing else.
func (s *State) FoldedModTime(key, layer string) (ok bool, unixSec int64) {
	fi, err := os.Stat(s.foldedPath(key, layer))
	if err != nil {
		return false, 0
	}
	return true, fi.ModTime().Unix()
}
