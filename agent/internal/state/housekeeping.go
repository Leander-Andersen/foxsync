package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"time"
)

// Housekeeping settings and notes that live only on this computer (DESIGN section 26).

const (
	trashDaysFile    = "trash-days"
	awaitingKeyFile  = "awaiting-key.json"
	awaitingSeenFile = "awaiting-key-notified"

	// MaxTrashDays bounds the retention setting (ten years).
	MaxTrashDays = 3650
)

// TrashDays is how many days a trashed profile folder is kept before the daemon removes it; 0 = never
// (the default: nothing in foxsync deletes anything unless the owner turns this on).
func (s *State) TrashDays() int {
	b, err := os.ReadFile(s.dataPath(trashDaysFile))
	if err != nil {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || n < 1 || n > MaxTrashDays {
		return 0
	}
	return n
}

// SetTrashDays stores the retention; days <= 0 turns the clean-up off. Kept on this computer only.
func (s *State) SetTrashDays(days int) error {
	if days > MaxTrashDays {
		return fmt.Errorf("the trash retention is at most %d days", MaxTrashDays)
	}
	if days <= 0 {
		if err := os.Remove(s.dataPath(trashDaysFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	return s.writeSecret(trashDaysFile, []byte(strconv.Itoa(days)+"\n"))
}

// TrashPurgeStamp is the file that remembers when the daemon last cleaned the trash (once a day).
func (s *State) TrashPurgeStamp() string { return s.dataPath("trash-purge") }

// WaitingDevice is another computer of the account that is approved but cannot read the profiles yet because
// this computer holds a key it lacks.
type WaitingDevice struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type waitingFile struct {
	CheckedAt int64           `json:"checked_at"` // unix ms
	Devices   []WaitingDevice `json:"devices"`
}

// SaveWaitingDevices records what the daemon last saw (an empty list removes the file). The tray reads it.
func (s *State) SaveWaitingDevices(devs []WaitingDevice, now time.Time) error {
	if len(devs) == 0 {
		if err := os.Remove(s.dataPath(awaitingKeyFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	b, _ := json.Marshal(waitingFile{CheckedAt: now.UnixMilli(), Devices: devs})
	return s.writeSecret(awaitingKeyFile, b)
}

// WaitingDevices returns the devices waiting for this computer's key, as the daemon last saw them; a note older
// than maxAge (the daemon stopped, or the answer is stale) counts as none.
func (s *State) WaitingDevices(now time.Time, maxAge time.Duration) []WaitingDevice {
	b, err := os.ReadFile(s.dataPath(awaitingKeyFile))
	if err != nil {
		return nil
	}
	var f waitingFile
	if json.Unmarshal(b, &f) != nil || now.Sub(time.UnixMilli(f.CheckedAt)) > maxAge {
		return nil
	}
	return f.Devices
}

// NotifiedWaiting returns the device ids a "waiting for your key" notification was already shown for.
func (s *State) NotifiedWaiting() map[string]bool {
	out := map[string]bool{}
	b, err := os.ReadFile(s.dataPath(awaitingSeenFile))
	if err != nil {
		return out
	}
	for _, l := range strings.Fields(string(b)) {
		out[l] = true
	}
	return out
}

// SetNotifiedWaiting remembers the ids (only ever the ones still waiting, so the file cannot grow).
func (s *State) SetNotifiedWaiting(ids []string) error {
	if len(ids) == 0 {
		if err := os.Remove(s.dataPath(awaitingSeenFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	return s.writeSecret(awaitingSeenFile, []byte(strings.Join(ids, "\n")+"\n"))
}
