package state

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"time"
)

// QuotaNote is what the daemon last learned from a 429 quota_exceeded answer (DESIGN section 32). The tray and
// the local GUI read it to say why syncing is paused; the daemon removes it after a successful sync.
type QuotaNote struct {
	Quota   string `json:"quota"` // storage_bytes | commits_per_day | snapshot_rows
	Limit   int64  `json:"limit"`
	Used    int64  `json:"used"`
	Message string `json:"message"` // plain-language text, as printed by the CLI
	At      int64  `json:"at"`      // unix ms of the refusal
	RetryAt int64  `json:"retry_at"`
	// AgentVersion is the version that was refused (agent_too_old): after an update the note is stale and is ignored
	AgentVersion string `json:"agent_version,omitempty"`
	// Copies are the profile copies (Mapping.Key) that were refused and have not got through since. Empty in notes of
	// older versions.
	Copies []string `json:"copies,omitempty"`
	// Passed: something was committed since the refusal, so what it refused only may still be waiting.
	Passed bool `json:"passed,omitempty"`
}

// RunningVersion is the version of the program that reads the note (set by main). A "too old" note written by another
// version is not shown: the computer has been updated since.
var RunningVersion string

const quotaFile = "quota-note.json"

// SaveQuotaNote records a refusal (nil removes the note).
func (s *State) SaveQuotaNote(n *QuotaNote) error {
	if n == nil {
		if err := os.Remove(s.dataPath(quotaFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	b, _ := json.Marshal(n)
	return s.writeSecret(quotaFile, b)
}

// QuotaNote returns the recorded refusal, or nil when there is none or it is older than maxAge (the daemon stopped,
// or the situation was resolved without the daemon noticing).
func (s *State) QuotaNote(now time.Time, maxAge time.Duration) *QuotaNote {
	b, err := os.ReadFile(s.dataPath(quotaFile))
	if err != nil {
		return nil
	}
	var n QuotaNote
	if json.Unmarshal(b, &n) != nil || len(n.Message) > 400 || now.Sub(time.UnixMilli(n.At)) > maxAge {
		return nil
	}
	if n.Quota == "agent_too_old" && RunningVersion != "" && n.AgentVersion != RunningVersion {
		return nil
	}
	return &n
}
