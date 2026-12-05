package state

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"time"
)

// A key share that could not be completed yet because the server does not hold the target computer's own copy of
// the key (key_not_held). The owner already compared the fingerprint with that device's public key, so the device id
// and the confirmed public key are kept here and the share is retried by itself (the daemon's key refresh), without
// typing the fingerprint again. A pending share is dropped after PendingShareTTL, when the device's public key no
// longer matches, or when the device is no longer waiting.

// PendingShareTTL is how long a pending share stays valid.
const PendingShareTTL = 7 * 24 * time.Hour

const pendingSharesFile = "pending-shares.json"

// PendingShare is one confirmed share waiting for the target device's key copy.
type PendingShare struct {
	DeviceID  string `json:"device_id"`
	Pubkey    string `json:"pubkey"` // the public key the owner confirmed by fingerprint
	CreatedAt int64  `json:"created_at"`
}

func (s *State) loadPendingShares() []PendingShare {
	b, err := os.ReadFile(s.dataPath(pendingSharesFile))
	if err != nil {
		return nil
	}
	var v []PendingShare
	if json.Unmarshal(b, &v) != nil {
		return nil
	}
	return v
}

// PendingShares lists the pending shares that have not expired.
func (s *State) PendingShares(now time.Time) []PendingShare {
	var out []PendingShare
	for _, p := range s.loadPendingShares() {
		if now.Sub(time.UnixMilli(p.CreatedAt)) <= PendingShareTTL {
			out = append(out, p)
		}
	}
	return out
}

func (s *State) updatePendingShares(fn func([]PendingShare) []PendingShare) error {
	unlock, err := s.flock("pending-shares.lock", true)
	if err != nil {
		return err
	}
	defer unlock()
	v := fn(s.loadPendingShares())
	if len(v) == 0 {
		if err := os.Remove(s.dataPath(pendingSharesFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.writeSecret(pendingSharesFile, append(b, '\n'))
}

// AddPendingShare records (or refreshes) the pending share for a device.
func (s *State) AddPendingShare(p PendingShare) error {
	return s.updatePendingShares(func(v []PendingShare) []PendingShare {
		out := []PendingShare{p}
		for _, o := range v {
			if o.DeviceID != p.DeviceID {
				out = append(out, o)
			}
		}
		return out
	})
}

// DropPendingShare removes the pending share of a device. Expired ones are dropped too.
func (s *State) DropPendingShare(deviceID string, now time.Time) error {
	return s.updatePendingShares(func(v []PendingShare) []PendingShare {
		var out []PendingShare
		for _, o := range v {
			if o.DeviceID != deviceID && now.Sub(time.UnixMilli(o.CreatedAt)) <= PendingShareTTL {
				out = append(out, o)
			}
		}
		return out
	})
}
