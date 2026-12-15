package state

import (
	"encoding/json"
	"os"
	"time"
)

// Account-wide sync settings managed from the web app (DESIGN section 20). The daemon fetches them on its
// poll and keeps the last known copy here, so an offline daemon (and the tray, the CLI) still know them.

const syncSettingsFile = "sync-settings.json"

// Built-in defaults when nothing is configured anywhere.
const (
	DefaultPushEvery = 10 * time.Minute
	DefaultPollEvery = 3 * time.Minute
)

type SyncSettingsCache struct {
	PushEveryMin  *int    `json:"push_every_min"`
	PollEveryMin  *int    `json:"poll_every_min"`
	Paused        bool    `json:"paused"`
	AutoUpdate    *bool   `json:"auto_update"`    // account-level "install updates automatically"; nil = not set = on
	UpdateChannel *string `json:"update_channel"` // account default update channel (main | beta); nil = not set = main
	FetchedAt     int64   `json:"fetched_at"`     // unix ms of the last successful fetch (0 = never)
}

func (s *State) LoadSyncSettings() SyncSettingsCache {
	var v SyncSettingsCache
	if b, err := os.ReadFile(s.dataPath(syncSettingsFile)); err == nil {
		_ = json.Unmarshal(b, &v)
	}
	return v
}

func (s *State) SaveSyncSettings(v SyncSettingsCache) error {
	b, _ := json.Marshal(v)
	return s.writeSecret(syncSettingsFile, append(b, '\n'))
}

// AccountPaused: the web app's account-wide "pause all syncing" is on (last known value).
func (s *State) AccountPaused() bool { return s.LoadSyncSettings().Paused }

// Effective is one resolved interval and where it came from.
type Effective struct {
	Every   time.Duration `json:"-"`
	Minutes int           `json:"minutes"`
	Source  string        `json:"source"`
}

// EffectiveIntervals resolves the upload (push) and check (poll) intervals. Precedence: an explicit
// daemon flag (flagPush / flagPoll, zero = none) > the account setting from the web app > this computer's
// config.json (sync_interval_minutes, push only) > the built-in default.
func (s *State) EffectiveIntervals(cfg *Config, flagPush, flagPoll time.Duration) (push, poll Effective) {
	set := s.LoadSyncSettings()
	pick := func(flag time.Duration, acct *int, cfgMin int, def time.Duration) Effective {
		switch {
		case flag > 0:
			return Effective{flag, int(flag / time.Minute), "daemon command-line flag"}
		case acct != nil:
			return Effective{time.Duration(*acct) * time.Minute, *acct, "account setting (web app)"}
		case cfgMin > 0:
			return Effective{time.Duration(cfgMin) * time.Minute, cfgMin, "this computer's config.json"}
		}
		return Effective{def, int(def / time.Minute), "built-in default"}
	}
	cm := 0
	if cfg != nil {
		cm = cfg.SyncIntervalMinutes
	}
	return pick(flagPush, set.PushEveryMin, cm, DefaultPushEvery), pick(flagPoll, set.PollEveryMin, 0, DefaultPollEvery)
}
