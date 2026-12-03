package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"time"

	"foxsync/internal/crypt"
)

// Local trust records (DESIGN section 31). A key is in keyring.json only when this device trusts it: an
// untrusted key the server offers is never stored, so the keyring itself is the trusted set. keytrust.json
// remembers HOW each key became trusted (for the owner and for diagnostics), and the primary key id this device
// last accepted. pins.json pins each synced profile to the key id it was first seen with; gens.json keeps the
// highest manifest generation seen per (profile, layer) for rollback protection.

// How a key became trusted.
const (
	TrustUpgrade   = "upgrade"   // already in the keyring when 0.8.0 first ran
	TrustCreated   = "created"   // this device made the key
	TrustRecovery  = "recovery"  // the owner typed the recovery key
	TrustEndorsed  = "endorsed"  // carries a valid endorsement from a trusted key (By)
	TrustConfirmed = "confirmed" // the owner compared the key check code with the sharing device
)

// KeyTrust is the record of one trusted key.
type KeyTrust struct {
	How string `json:"how"`
	By  string `json:"by,omitempty"` // endorsing key id
	At  int64  `json:"at"`           // unix ms
}

type trustFile struct {
	Keys    map[string]KeyTrust `json:"keys"`
	Primary string              `json:"primary,omitempty"`
}

func (s *State) loadTrust() (*trustFile, error) {
	f := &trustFile{Keys: map[string]KeyTrust{}}
	b, err := os.ReadFile(s.dataPath("keytrust.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, f); err != nil {
		return nil, fmt.Errorf("keytrust.json: %w", err)
	}
	if f.Keys == nil {
		f.Keys = map[string]KeyTrust{}
	}
	return f, nil
}

func (s *State) updateTrust(fn func(*trustFile)) error {
	unlock, err := s.flock("keytrust.lock", true)
	if err != nil {
		return err
	}
	defer unlock()
	f, err := s.loadTrust()
	if err != nil {
		return err
	}
	fn(f)
	b, _ := json.MarshalIndent(f, "", "  ")
	return s.writeSecret("keytrust.json", append(b, '\n'))
}

// KeyTrusts returns how each trusted key became trusted.
func (s *State) KeyTrusts() map[string]KeyTrust {
	f, err := s.loadTrust()
	if err != nil {
		return map[string]KeyTrust{}
	}
	return f.Keys
}

// AddTrustedKey stores a key this device trusts and records why. It reports whether the key was new.
func (s *State) AddTrustedKey(keyID string, mk crypt.MasterKey, how, by string) (bool, error) {
	isNew, err := s.AddKey(keyID, mk)
	if err != nil {
		return false, err
	}
	return isNew, s.updateTrust(func(f *trustFile) {
		if _, ok := f.Keys[keyID]; !ok {
			f.Keys[keyID] = KeyTrust{How: how, By: by, At: time.Now().UnixMilli()}
		}
	})
}

// AdoptUpgradeTrust records every key already in the keyring that has no trust record as trusted "upgrade": the keys
// a device holds when it first runs a version that pins keys are trusted (trust on first use of the upgrade).
func (s *State) AdoptUpgradeTrust() error {
	ring, err := s.Keyring()
	if err != nil {
		return err
	}
	cur := s.KeyTrusts()
	missing := false
	for id := range ring {
		if _, ok := cur[id]; !ok {
			missing = true
		}
	}
	if !missing {
		return nil
	}
	return s.updateTrust(func(f *trustFile) {
		for id := range ring {
			if _, ok := f.Keys[id]; !ok {
				f.Keys[id] = KeyTrust{How: TrustUpgrade, At: time.Now().UnixMilli()}
			}
		}
	})
}

// TrustedPrimary is the primary key id this device last accepted ("" = none yet).
func (s *State) TrustedPrimary() string {
	f, err := s.loadTrust()
	if err != nil {
		return ""
	}
	return f.Primary
}

// SetTrustedPrimary records the primary key id this device accepts for new profiles.
func (s *State) SetTrustedPrimary(kid string) error {
	return s.updateTrust(func(f *trustFile) { f.Primary = kid })
}

// ---- profile -> key pins ----

// ProfileKeyPin is the key id a synced profile is pinned to on this device ("" = not pinned yet).
func (s *State) ProfileKeyPin(lid string) string {
	m, err := s.loadKV("pins.json")
	if err != nil {
		return ""
	}
	return m[lid]
}

// SetProfileKeyPin pins a synced profile to a key id. It never changes an existing pin; it reports the pin in force.
func (s *State) SetProfileKeyPin(lid, kid string) (string, error) {
	pin := kid
	err := s.updateKV("pins.json", func(m kv) {
		if cur, ok := m[lid]; ok && cur != "" {
			pin = cur
			return
		}
		m[lid] = kid
	})
	return pin, err
}

// ---- manifest generations (rollback protection) ----

// SeenGen is the highest manifest generation seen for (profile, layer); 0 means no authenticated (v2) manifest yet.
func (s *State) SeenGen(lid, layer string) int64 {
	m, err := s.loadKV("gens.json")
	if err != nil {
		return 0
	}
	n, _ := strconv.ParseInt(m[key(lid, layer)], 10, 64)
	return n
}

// NoteGen raises the highest generation seen for (profile, layer); it never lowers it.
func (s *State) NoteGen(lid, layer string, gen int64) error {
	return s.updateKV("gens.json", func(m kv) {
		if cur, _ := strconv.ParseInt(m[key(lid, layer)], 10, 64); gen > cur {
			m[key(lid, layer)] = strconv.FormatInt(gen, 10)
		}
	})
}

// ---- keys the server offered that this device does not trust (for the tray and the daemon log) ----

// PendingKeyNote is one unconfirmed key, without any key material.
type PendingKeyNote struct {
	KeyID string `json:"key_id"`
	Code  string `json:"code"`
}

type pendingKeysDoc struct {
	CheckedAt int64            `json:"checked_at"`
	Keys      []PendingKeyNote `json:"keys"`
}

const pendingKeysFile = "pending-keys.json"

// SavePendingKeys records the unconfirmed keys the last refresh saw (none removes the file). The tray reads it.
func (s *State) SavePendingKeys(keys []PendingKeyNote, now time.Time) error {
	if len(keys) == 0 {
		if err := os.Remove(s.dataPath(pendingKeysFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	b, _ := json.Marshal(pendingKeysDoc{CheckedAt: now.UnixMilli(), Keys: keys})
	return s.writeSecret(pendingKeysFile, b)
}

// PendingKeys returns the unconfirmed keys as last recorded; a note older than maxAge counts as none.
func (s *State) PendingKeys(now time.Time, maxAge time.Duration) []PendingKeyNote {
	b, err := os.ReadFile(s.dataPath(pendingKeysFile))
	if err != nil {
		return nil
	}
	var f pendingKeysDoc
	if json.Unmarshal(b, &f) != nil || now.Sub(time.UnixMilli(f.CheckedAt)) > maxAge {
		return nil
	}
	return f.Keys
}
