package state

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
)

const rejectedFile = "rejected.json"

type rejectedNote struct {
	Device   string `json:"device"` // the login that was refused: the note says nothing about a later one
	Notified bool   `json:"notified,omitempty"`
}

func (s *State) rejectedNote() *rejectedNote {
	b, err := os.ReadFile(s.dataPath(rejectedFile))
	if err != nil {
		return nil
	}
	var n rejectedNote
	if json.Unmarshal(b, &n) != nil {
		return nil
	}
	if cfg, err := s.LoadConfig(); err != nil || cfg.DeviceID == "" || cfg.DeviceID != n.Device {
		return nil
	}
	return &n
}

// SetRejected records that the server refused the login of this computer (it was revoked), or that it accepts it.
func (s *State) SetRejected(rejected bool) error {
	if !rejected {
		if err := os.Remove(s.dataPath(rejectedFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if s.rejectedNote() != nil {
		return nil
	}
	cfg, err := s.LoadConfig()
	if err != nil {
		return err
	}
	b, _ := json.Marshal(rejectedNote{Device: cfg.DeviceID})
	return s.writeSecret(rejectedFile, b)
}

// Rejected reports that the server refused the present login of this computer.
func (s *State) Rejected() bool { return s.rejectedNote() != nil }

// TakeRejectedNotice is true once per refused login: the tray shows one notification.
func (s *State) TakeRejectedNotice() bool {
	n := s.rejectedNote()
	if n == nil || n.Notified {
		return false
	}
	n.Notified = true
	b, _ := json.Marshal(n)
	return s.writeSecret(rejectedFile, b) == nil
}
