package state

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"sort"
)

// "Deleted on the server" notices (DESIGN section 24). When a synced profile is deleted on the server, every
// computer that had a local profile linked to it unlinks it by itself (the local profile is never touched)
// and records one notice per local profile here, until the owner decides: keep it as a normal profile, or
// move it to the trash.

// DeletedNotice is one local profile that was unlinked because its synced profile was deleted.
type DeletedNotice struct {
	ID          string `json:"id"`
	LogicalID   string `json:"logical_id"`
	LogicalName string `json:"logical_name"`
	Path        string `json:"path"`   // the local profile folder, kept as it was
	Family      string `json:"family"` // firefox | waterfox
	LocalName   string `json:"local_name,omitempty"`
	DeletedAt   int64  `json:"deleted_at,omitempty"` // unix ms, as the server recorded it (0 = not known)
	DetectedAt  int64  `json:"detected_at"`          // unix ms, when this computer noticed
	// Link is the link that was taken off because of the deletion, so that it can be put back as it was when the
	// profile is restored. Absent on a notice written by an older version, which is left to the owner.
	Link *Mapping `json:"link,omitempty"`
}

const noticesFile = "deleted-notices.json"

// NoticeID is stable for one (synced profile, local folder) pair, so noticing twice records once.
func NoticeID(logicalID, path string) string {
	h := sha256.Sum256([]byte(logicalID + "\x00" + path))
	return hex.EncodeToString(h[:6])
}

func (s *State) loadNotices() ([]DeletedNotice, error) {
	b, err := os.ReadFile(s.dataPath(noticesFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var v []DeletedNotice
	if json.Unmarshal(b, &v) != nil {
		return nil, nil // a damaged list never blocks syncing
	}
	return v, nil
}

// Notices lists the open notices, newest first. Errors read as "none".
func (s *State) Notices() []DeletedNotice {
	v, _ := s.loadNotices()
	sort.SliceStable(v, func(i, j int) bool { return v[i].DetectedAt > v[j].DetectedAt })
	if v == nil {
		v = []DeletedNotice{}
	}
	return v
}

func (s *State) updateNotices(fn func([]DeletedNotice) []DeletedNotice) error {
	unlock, err := s.flock("notices.lock", true)
	if err != nil {
		return err
	}
	defer unlock()
	v, err := s.loadNotices()
	if err != nil {
		return err
	}
	v = fn(v)
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.writeSecret(noticesFile, append(b, '\n'))
}

// AddNotice records a notice unless one with the same ID is already open.
func (s *State) AddNotice(n DeletedNotice) error {
	if n.ID == "" {
		n.ID = NoticeID(n.LogicalID, n.Path)
	}
	return s.updateNotices(func(v []DeletedNotice) []DeletedNotice {
		for _, o := range v {
			if o.ID == n.ID {
				return v
			}
		}
		return append(v, n)
	})
}

// DismissNotice removes the notice with this id. It reports whether one was removed.
func (s *State) DismissNotice(id string) (bool, error) {
	found := false
	err := s.updateNotices(func(v []DeletedNotice) []DeletedNotice {
		out := v[:0:0]
		for _, o := range v {
			if o.ID == id {
				found = true
				continue
			}
			out = append(out, o)
		}
		return out
	})
	return found, err
}

// Notice finds an open notice by id.
func (s *State) Notice(id string) *DeletedNotice {
	for _, n := range s.Notices() {
		if n.ID == id {
			c := n
			return &c
		}
	}
	return nil
}
