package state

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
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

// SkippedRead is Skipped with the read error: a damaged file must not read as "nothing was left out".
func (s *State) SkippedRead(pid, layer string) ([]string, error) {
	m, err := s.loadKV("skipped.json")
	if err != nil {
		return nil, err
	}
	if v := m[key(pid, layer)]; v != "" {
		return strings.Split(v, "\n"), nil
	}
	return nil, nil
}

// RawQuotaNote is the recorded refusal whatever version wrote it and however old it is (nil: there is none).
func (s *State) RawQuotaNote() (*QuotaNote, error) {
	var n QuotaNote
	ok, err := readJSON(s.dataPath(quotaFile), &n)
	if !ok || err != nil {
		return nil, err
	}
	return &n, nil
}

// readJSON reads a state file (false: there is none).
func readJSON(path string, v any) (bool, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(b, v)
}

// DamagedFiles lists the state files that exist and cannot be read or understood. The normal helpers treat several of
// them as empty, which would read as "nothing is wrong".
func (s *State) DamagedFiles() []string {
	var out []string
	check := func(path string, v any) {
		if _, err := readJSON(path, v); err != nil {
			out = append(out, filepath.Base(path))
		}
	}
	for _, n := range []string{"bases.json", "times.json", "skipped.json"} {
		check(s.dataPath(n), &kv{})
	}
	check(s.dataPath("guard.json"), &map[string]GuardEntry{})
	check(s.dataPath(syncSettingsFile), &SyncSettingsCache{})
	check(s.dataPath(quotaFile), &QuotaNote{})
	es, err := os.ReadDir(s.dataPath("folded"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		out = append(out, "folded")
	}
	for _, e := range es {
		if strings.HasSuffix(e.Name(), ".json") {
			check(s.dataPath("folded", e.Name()), &Folded{})
		}
	}
	return out
}
