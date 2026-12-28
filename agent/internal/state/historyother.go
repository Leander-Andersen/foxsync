package state

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"foxsync/internal/fsutil"
)

// OtherHistory is what this computer keeps about adding other browsers' history to one linked profile (design 115).
type OtherHistory struct {
	Heads map[string]string `json:"heads,omitempty"` // browser -> the snapshot last added
	Note  string            `json:"note,omitempty"`  // what the last round did, or why it did not
}

func (s *State) otherPath(key, ext string) string {
	return s.dataPath("history", foldedPrefix(key)+ext)
}

// OtherHistory reads the record of a mapping (empty when there is none).
func (s *State) OtherHistory(key string) (OtherHistory, error) {
	var r OtherHistory
	b, err := os.ReadFile(s.otherPath(key, ".json"))
	if errors.Is(err, fs.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	return r, json.Unmarshal(b, &r)
}

// SetOtherHistory writes it.
func (s *State) SetOtherHistory(key string, r OtherHistory) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return s.writeOther(key, ".json", b)
}

func (s *State) writeOther(key, ext string, b []byte) error {
	if err := s.ensure(); err != nil {
		return err
	}
	p := s.otherPath(key, ext)
	if err := fsutil.MkdirPrivate(filepath.Dir(p)); err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(p, b, 0o600)
}

// SeenVisits is the record of the visits this profile has had: hash -> the visit's time. A record that cannot be read
// is an error, never an empty one, which would bring deleted visits back.
func (s *State) SeenVisits(key string) (map[uint64]int64, error) {
	b, err := os.ReadFile(s.otherPath(key, ".seen"))
	if errors.Is(err, fs.ErrNotExist) {
		return map[uint64]int64{}, nil
	}
	if err != nil {
		return nil, err
	}
	if len(b)%16 != 0 {
		return nil, errors.New("the record of seen visits is damaged")
	}
	out := make(map[uint64]int64, len(b)/16)
	for ; len(b) > 0; b = b[16:] {
		out[binary.LittleEndian.Uint64(b)] = int64(binary.LittleEndian.Uint64(b[8:]))
	}
	return out, nil
}

// SetSeenVisits writes the record, without visits from before since.
func (s *State) SetSeenVisits(key string, seen map[uint64]int64, since int64) error {
	b := make([]byte, 0, 16*len(seen))
	for h, t := range seen {
		if t >= since {
			b = binary.LittleEndian.AppendUint64(binary.LittleEndian.AppendUint64(b, h), uint64(t))
		}
	}
	return s.writeOther(key, ".seen", b)
}
