package state

import (
	"testing"
	"time"

	"foxsync/internal/paths"
)

func TestEffectiveIntervals(t *testing.T) {
	d := t.TempDir()
	s := &State{Env: paths.Env{Home: d, ConfigDir: d + "/c", DataDir: d + "/d"}}
	// nothing set anywhere: built-in defaults
	push, poll := s.EffectiveIntervals(&Config{}, 0, 0)
	if push.Every != 10*time.Minute || push.Source != "built-in default" || poll.Every != 3*time.Minute || poll.Source != "built-in default" {
		t.Fatalf("defaults: %+v %+v", push, poll)
	}
	// config.json sets push only
	push, poll = s.EffectiveIntervals(&Config{SyncIntervalMinutes: 20}, 0, 0)
	if push.Minutes != 20 || push.Source != "this computer's config.json" || poll.Source != "built-in default" {
		t.Fatalf("config: %+v %+v", push, poll)
	}
	// the account setting beats config.json
	five, two := 5, 2
	if err := s.SaveSyncSettings(SyncSettingsCache{PushEveryMin: &five, PollEveryMin: &two, Paused: true}); err != nil {
		t.Fatal(err)
	}
	push, poll = s.EffectiveIntervals(&Config{SyncIntervalMinutes: 20}, 0, 0)
	if push.Minutes != 5 || poll.Minutes != 2 || push.Source != "account setting (web app)" {
		t.Fatalf("account: %+v %+v", push, poll)
	}
	if !s.AccountPaused() {
		t.Fatal("pause not read back")
	}
	// an explicit daemon flag beats everything
	push, _ = s.EffectiveIntervals(nil, 3*time.Second, 0)
	if push.Every != 3*time.Second || push.Source != "daemon command-line flag" {
		t.Fatalf("flag: %+v", push)
	}
	// a damaged cache falls back to defaults instead of failing
	_ = s.writeSecret(syncSettingsFile, []byte("{nope"))
	if push, _ = s.EffectiveIntervals(nil, 0, 0); push.Every != 10*time.Minute || s.AccountPaused() {
		t.Fatalf("damaged cache: %+v", push)
	}
}
