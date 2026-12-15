package state

import (
	"encoding/json"
	"os"
	"strings"
	"sync"

	"foxsync/internal/release"
)

// Update control state (DESIGN section 49): the floor (AS-7) and the last look at the server's target.

const (
	floorFile      = "update-floor"
	floorLockFile  = "update-floor.lock"
	targetNoteFile = "update-target.json"
)

var floorMu sync.Mutex

// UpdateFloor is the highest min_version this computer has ever seen in a signed manifest ("" if none). No release
// below it is ever installed, and a manifest below it is refused. It only ever goes up, and there is no expiry.
func (s *State) UpdateFloor() string {
	b, err := os.ReadFile(s.dataPath(floorFile))
	if err != nil {
		return ""
	}
	v := strings.TrimSpace(string(b))
	if _, err := release.Compare(v, v); err != nil {
		return ""
	}
	return v
}

// RaiseUpdateFloor stores v when it is higher than the current floor.
func (s *State) RaiseUpdateFloor(v string) {
	if _, err := release.Compare(v, v); err != nil {
		return
	}
	floorMu.Lock()
	defer floorMu.Unlock()
	// two foxsync processes (daemon, CLI, GUI) may raise it at the same time: read-compare-write under a file lock
	if unlock, err := s.flock(floorLockFile, true); err == nil {
		defer unlock()
	}
	cur := s.UpdateFloor()
	if cur != "" {
		if c, err := release.Compare(cur, v); err != nil || c >= 0 {
			return
		}
	}
	_ = s.writeSecret(floorFile, []byte(v+"\n"))
}

// TargetNote is the last answer to "what version does the server want this computer to run, and what do we do".
type TargetNote struct {
	Target    string `json:"target"`
	Rollback  bool   `json:"rollback,omitempty"`
	Action    string `json:"action"` // release.Action
	Floor     string `json:"floor,omitempty"`
	Locked    bool   `json:"locked,omitempty"` // the administrator locked every computer to Target
	CheckedAt int64  `json:"checked_at"`       // unix ms
	// Channel and ChannelSource: what the server announced on its last device response (main | beta; server | account)
	Channel       string `json:"channel,omitempty"`
	ChannelSource string `json:"channel_source,omitempty"`
}

// SaveTargetNote records the note (read by the GUI, the tray and `foxsync status`).
func (s *State) SaveTargetNote(n TargetNote) error {
	b, _ := json.Marshal(n)
	return s.writeSecret(targetNoteFile, append(b, '\n'))
}

// LoadTargetNote returns the last recorded note, nil when there is none.
func (s *State) LoadTargetNote() *TargetNote {
	b, err := os.ReadFile(s.dataPath(targetNoteFile))
	if err != nil {
		return nil
	}
	var n TargetNote
	if json.Unmarshal(b, &n) != nil || n.Target == "" {
		return nil
	}
	return &n
}
