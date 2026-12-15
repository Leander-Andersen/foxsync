package state

import (
	"errors"
	"io/fs"
	"os"
	"strings"
)

// Update channels (DESIGN section 49.7). main = the newest plain release, beta = the newest published version of
// any kind. The choice mirrors "install updates automatically": an account default (web app, stored on the server,
// cached in sync-settings.json) and this computer's own override (a local file, never sent to the server).
//
// Precedence: this computer's override > the account default > main. An administrator's lock on a version beats
// the channel on the server side; this file only resolves which channel the computer asks for.

const deviceChannelFile = "update-channel-device"

// Channel names, and the device override value that means "follow the account".
const (
	ChannelMain    = "main"
	ChannelBeta    = "beta"
	ChannelAccount = "account"
)

// ValidChannel reports whether c is a channel name.
func ValidChannel(c string) bool { return c == ChannelMain || c == ChannelBeta }

// ValidDeviceChannel reports whether mode is one of the three device override values.
func ValidDeviceChannel(mode string) bool { return mode == ChannelAccount || ValidChannel(mode) }

// DeviceChannel is this computer's override (ChannelAccount when none is set or the file is damaged).
func (s *State) DeviceChannel() string {
	b, err := os.ReadFile(s.dataPath(deviceChannelFile))
	if err != nil {
		return ChannelAccount
	}
	if m := strings.TrimSpace(string(b)); ValidChannel(m) {
		return m
	}
	return ChannelAccount
}

// SetDeviceChannel stores the override under the state directory (never sent to the server).
func (s *State) SetDeviceChannel(mode string) error {
	if !ValidDeviceChannel(mode) {
		return errors.New("the device channel must be account, main or beta")
	}
	if mode == ChannelAccount {
		if err := os.Remove(s.dataPath(deviceChannelFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	return s.writeSecret(deviceChannelFile, []byte(mode+"\n"))
}

// Channel is the resolved channel and where it came from.
type Channel struct {
	Name    string  `json:"name"`    // main | beta
	Source  string  `json:"source"`  // this computer | account default | default
	Account *string `json:"account"` // the account default (nil = not set = main)
	Device  string  `json:"device"`  // account | main | beta
}

// ResolveChannel applies the precedence. An unknown account value counts as not set.
func ResolveChannel(device string, account *string) Channel {
	if account != nil && !ValidChannel(*account) {
		account = nil
	}
	r := Channel{Account: account, Device: device}
	switch {
	case ValidChannel(device):
		r.Name, r.Source = device, "this computer"
	case account != nil:
		r.Name, r.Source = *account, "account default"
	default:
		r.Name, r.Source = ChannelMain, "default"
	}
	return r
}

// Describe is the plain line for the status output: "beta (this computer)", "main (account default)", or, when an
// administrator locked every computer to a version, "locked by the administrator to 0.11.0-b.2".
func (c Channel) Describe(locked bool, lockVersion string) string {
	if locked && lockVersion != "" {
		return "locked by the administrator to " + lockVersion
	}
	return c.Name + " (" + c.Source + ")"
}

// EffectiveChannel resolves the channel from this computer's override and the cached account default.
func (s *State) EffectiveChannel() Channel {
	return ResolveChannel(s.DeviceChannel(), s.LoadSyncSettings().UpdateChannel)
}
