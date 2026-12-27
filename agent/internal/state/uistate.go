package state

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"time"

	"foxsync/internal/fsutil"
)

// ---- user pause (tray / `foxsync pause`) ----

// pausedFile exists while the user has paused background syncing. The daemon checks it every round;
// explicit commands (`foxsync sync`, "Sync now") ignore it.
const pausedFile = "paused"

// UserPaused reports whether background syncing is paused by the user.
func (s *State) UserPaused() bool {
	_, err := os.Lstat(s.dataPath(pausedFile))
	return err == nil
}

// SetUserPaused creates or removes the pause marker.
func (s *State) SetUserPaused(p bool) error {
	if err := s.ensure(); err != nil {
		return err
	}
	if p {
		return fsutil.WriteFileAtomic(s.dataPath(pausedFile), []byte("paused\n"), 0o600)
	}
	if err := os.Remove(s.dataPath(pausedFile)); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return s.SetTime("resume", "device", time.Now().UnixMilli()) // doctor counts no waiting from before this
}

// ---- first-run walkthrough state (DESIGN section 18) ----

// Setup is what the first-run walkthrough must remember across restarts of the GUI.
type Setup struct {
	// RecoveryPending is true from the moment this device created the account key until the owner
	// confirmed in the GUI that the recovery key was saved. The key itself is not stored here: it is
	// re-derived from the keyring (KeyID names it).
	RecoveryPending bool   `json:"recovery_pending,omitempty"`
	KeyID           string `json:"key_id,omitempty"`
	// Done is set when the owner leaves the walkthrough ("Finish"); a device that already has linked
	// profiles never shows it.
	Done bool `json:"done,omitempty"`
	// WantKeys: this computer went on with another account (DESIGN section 91), and these are that account's keys: it
	// is not set up until it holds one of them, although its keyring is not empty.
	WantKeys []string `json:"want_keys,omitempty"`
}

const setupFile = "setup.json"

func (s *State) LoadSetup() (*Setup, error) {
	b, err := os.ReadFile(s.dataPath(setupFile))
	if errors.Is(err, fs.ErrNotExist) {
		return &Setup{}, nil
	}
	if err != nil {
		return nil, err
	}
	var v Setup
	if err := json.Unmarshal(b, &v); err != nil {
		return &Setup{}, nil // a damaged marker must never lock the owner out of the GUI
	}
	return &v, nil
}

func (s *State) SaveSetup(v *Setup) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.writeSecret(setupFile, append(b, '\n'))
}

// UpdateSetup loads, modifies and saves the marker under a short lock.
func (s *State) UpdateSetup(fn func(*Setup)) (*Setup, error) {
	unlock, err := s.flock("setup.lock", true)
	if err != nil {
		return nil, err
	}
	defer unlock()
	v, err := s.LoadSetup()
	if err != nil {
		return nil, err
	}
	fn(v)
	return v, s.SaveSetup(v)
}

// ---- GUI session (the address of a running `foxsync ui`) ----

// UISession is the address of the running local GUI server, so `foxsync gui` and the tray reuse it.
type UISession struct {
	URL string `json:"url"` // http://127.0.0.1:<port>/#t=<token>
	PID int    `json:"pid"`
	// Starter: the server is the computer-wide program's, which only installs (DESIGN section 102.4).
	Starter bool `json:"starter,omitempty"`
}

const uiSessionFile = "ui-session.json"

func (s *State) SaveUISession(v UISession) error {
	b, _ := json.Marshal(v)
	return s.writeSecret(uiSessionFile, append(b, '\n'))
}

func (s *State) LoadUISession() (*UISession, error) {
	b, err := os.ReadFile(s.dataPath(uiSessionFile))
	if err != nil {
		return nil, err
	}
	var v UISession
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, err
	}
	return &v, nil
}

// ClearUISession removes the file only when it still names this process.
func (s *State) ClearUISession(pid int) {
	if v, err := s.LoadUISession(); err == nil && v.PID == pid {
		_ = os.Remove(s.dataPath(uiSessionFile))
	}
}
