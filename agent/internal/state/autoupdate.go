package state

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"strings"

	"foxsync/internal/release"
)

// User-controllable automatic updates (DESIGN section 22).
//
// Precedence: server policy auto_update=false (owner kill switch, wins over everything) > this device's
// override > the account setting (web app) > default (on). Whatever the result, the daemon still looks for a
// newer release once a day and records it (update-available.json) so the GUI, the tray and `foxsync status`
// can offer "Update available - Install"; the manual `foxsync update` always works.

const (
	deviceAutoFile = "auto-update-device"
	pendingFile    = "update-available.json"
)

// Device override values.
const (
	DeviceAccount = "account" // follow the account setting (no override)
	DeviceAlways  = "always"
	DeviceNever   = "never"
)

// ValidDeviceAutoUpdate reports whether mode is one of the three override values.
func ValidDeviceAutoUpdate(mode string) bool {
	return mode == DeviceAccount || mode == DeviceAlways || mode == DeviceNever
}

// DeviceAutoUpdate is this computer's override (DeviceAccount when none is set or the file is damaged).
func (s *State) DeviceAutoUpdate() string {
	b, err := os.ReadFile(s.dataPath(deviceAutoFile))
	if err != nil {
		return DeviceAccount
	}
	if m := strings.TrimSpace(string(b)); m == DeviceAlways || m == DeviceNever {
		return m
	}
	return DeviceAccount
}

// SetDeviceAutoUpdate stores the override under the state directory (never sent to the server).
func (s *State) SetDeviceAutoUpdate(mode string) error {
	if !ValidDeviceAutoUpdate(mode) {
		return errors.New("the computer setting must be account, always or never")
	}
	if mode == DeviceAccount {
		if err := os.Remove(s.dataPath(deviceAutoFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	return s.writeSecret(deviceAutoFile, []byte(mode+"\n"))
}

// AutoUpdate is the resolved setting and where it came from.
type AutoUpdate struct {
	On        bool   `json:"on"`
	Source    string `json:"source"`
	Account   *bool  `json:"account"` // the account setting (nil = not set)
	Device    string `json:"device"`  // account | always | never
	PolicyOff bool   `json:"policy_off"`
}

// ResolveAutoUpdate applies the precedence. policyAllows is policy.AutoUpdateEnabled().
func ResolveAutoUpdate(policyAllows bool, device string, account *bool) AutoUpdate {
	r := AutoUpdate{Account: account, Device: device, PolicyOff: !policyAllows}
	switch {
	case !policyAllows:
		r.On, r.Source = false, "server policy (auto_update=false)"
	case device == DeviceAlways:
		r.On, r.Source = true, "this computer's setting"
	case device == DeviceNever:
		r.On, r.Source = false, "this computer's setting"
	case account != nil:
		r.On, r.Source = *account, "account setting (website)"
	default:
		r.On, r.Source = true, "default"
	}
	return r
}

// EffectiveAutoUpdate resolves the setting from this computer's override and the cached account setting.
func (s *State) EffectiveAutoUpdate(policyAllows bool) AutoUpdate {
	return ResolveAutoUpdate(policyAllows, s.DeviceAutoUpdate(), s.LoadSyncSettings().AutoUpdate)
}

// PendingUpdate is a newer release the daemon (or `foxsync update --check`) found and that is not installed.
type PendingUpdate struct {
	Version   string `json:"version"`
	CheckedAt int64  `json:"checked_at"`           // unix ms
	PolicyOff bool   `json:"policy_off,omitempty"` // the server policy forbids automatic installs
}

// LoadPendingUpdate returns the recorded update, or nil when there is none or it is not newer than the
// running version (an install clears it, but a record left by an older run must never show a stale offer).
func (s *State) LoadPendingUpdate(running string) *PendingUpdate {
	b, err := os.ReadFile(s.dataPath(pendingFile))
	if err != nil {
		return nil
	}
	var p PendingUpdate
	if json.Unmarshal(b, &p) != nil || p.Version == "" {
		return nil
	}
	if c, err := release.Compare(running, p.Version); err != nil || c >= 0 {
		return nil
	}
	return &p
}

// RecordUpdate notes that version is available (keeps the policy flag the daemon recorded earlier).
func (s *State) RecordUpdate(version string, nowMS int64) error {
	p := PendingUpdate{Version: version, CheckedAt: nowMS}
	if b, err := os.ReadFile(s.dataPath(pendingFile)); err == nil {
		var old PendingUpdate
		if json.Unmarshal(b, &old) == nil {
			p.PolicyOff = old.PolicyOff
		}
	}
	return s.SetPendingUpdate(&p)
}

// SetPendingUpdate records p; nil clears the record.
func (s *State) SetPendingUpdate(p *PendingUpdate) error {
	if p == nil {
		if err := os.Remove(s.dataPath(pendingFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	b, _ := json.Marshal(p)
	return s.writeSecret(pendingFile, append(b, '\n'))
}
