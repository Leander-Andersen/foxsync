package state

import (
	"encoding/json"
	"os"
)

// What the health check (internal/health) cannot see by looking: the background sync and the update commands write it
// down as it happens. Times are unix milliseconds; "why" is a listed code of internal/diag, never an error text.

// HealthNote is health.json.
type HealthNote struct {
	// ServerFailSince: since when the server has not answered the background sync (0: it answers).
	ServerFailSince int64 `json:"server_fail_since,omitempty"`
	// Copies: per profile copy (Mapping.Key), only those with something to say.
	Copies map[string]CopyHealth `json:"copies,omitempty"`
	// Update: the last update attempt, when it failed.
	Update *UpdateFailure `json:"update,omitempty"`
	// UpdateWaitingSince: since when a newer version has been known and not installed.
	UpdateWaitingSince int64 `json:"update_waiting_since,omitempty"`
	// UpdateWaitingFor is the version that reads the two fields above: after an update they say nothing.
	UpdateWaitingFor string `json:"update_waiting_for,omitempty"`
}

// CopyHealth is one linked profile.
type CopyHealth struct {
	FailSince int64  `json:"fail_since,omitempty"`
	Why       string `json:"why,omitempty"`
	// HeldSince: since when changes have waited for the browser to close.
	HeldSince int64 `json:"held_since,omitempty"`
	Conflicts int   `json:"conflicts,omitempty"`
}

// UpdateFailure is a failed update: since the first of the failures in a row.
type UpdateFailure struct {
	Since   int64  `json:"since"`
	Why     string `json:"why"`
	Running string `json:"running"` // the version that tried
}

const healthFile = "health.json"

// Health reads the note; a missing or unreadable one is empty.
func (s *State) Health() HealthNote {
	var n HealthNote
	if b, err := os.ReadFile(s.dataPath(healthFile)); err == nil && json.Unmarshal(b, &n) != nil {
		return HealthNote{}
	}
	return n
}

// UpdateHealth changes the note under the lock of the small state files; nothing is written when nothing changed.
func (s *State) UpdateHealth(fn func(*HealthNote)) error {
	unlock, err := s.flock("kv.lock", true)
	if err != nil {
		return err
	}
	defer unlock()
	n := s.Health()
	was, _ := json.Marshal(n)
	fn(&n)
	for k, c := range n.Copies {
		if c == (CopyHealth{}) {
			delete(n.Copies, k)
		}
	}
	b, err := json.Marshal(n)
	if err != nil || string(b) == string(was) {
		return err
	}
	return s.writeSecret(healthFile, append(b, '\n'))
}

// UpdateCopyHealth changes what is noted about one profile copy.
func (s *State) UpdateCopyHealth(key string, fn func(*CopyHealth)) error {
	return s.UpdateHealth(func(n *HealthNote) {
		c := n.Copies[key]
		fn(&c)
		if n.Copies == nil {
			n.Copies = map[string]CopyHealth{}
		}
		n.Copies[key] = c
	})
}

// ReadData reads a small private state file by name (nil when there is none); WriteData replaces it.
func (s *State) ReadData(name string) []byte {
	b, _ := os.ReadFile(s.dataPath(name))
	return b
}

// WriteData replaces a small private state file.
func (s *State) WriteData(name string, b []byte) error { return s.writeSecret(name, b) }
