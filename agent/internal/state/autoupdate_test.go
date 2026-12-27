package state

import (
	"os"
	"testing"

	"foxsync/internal/paths"
)

func bp(b bool) *bool { return &b }

func TestResolveAutoUpdatePrecedence(t *testing.T) {
	cases := []struct {
		name    string
		policy  bool
		device  string
		account *bool
		on      bool
		source  string
	}{
		{"default is on", true, DeviceAccount, nil, true, "default"},
		{"account off", true, DeviceAccount, bp(false), false, "account setting (website)"},
		{"account on", true, DeviceAccount, bp(true), true, "account setting (website)"},
		{"device always beats account off", true, DeviceAlways, bp(false), true, "this computer's setting"},
		{"device never beats account on", true, DeviceNever, bp(true), false, "this computer's setting"},
		{"device never beats default", true, DeviceNever, nil, false, "this computer's setting"},
		{"device account follows the account", true, DeviceAccount, bp(false), false, "account setting (website)"},
		{"policy off beats device always", false, DeviceAlways, bp(true), false, "server policy (auto_update=false)"},
		{"policy off beats everything", false, DeviceAccount, nil, false, "server policy (auto_update=false)"},
	}
	for _, c := range cases {
		r := ResolveAutoUpdate(c.policy, c.device, c.account)
		if r.On != c.on || r.Source != c.source || r.PolicyOff == c.policy {
			t.Errorf("%s: got %+v", c.name, r)
		}
	}
}

func TestDeviceAutoUpdateAndEffective(t *testing.T) {
	d := t.TempDir()
	s := &State{Env: paths.Env{Home: d, ConfigDir: d + "/c", DataDir: d + "/d"}}
	if s.DeviceAutoUpdate() != DeviceAccount {
		t.Fatal("default must be account")
	}
	if err := s.SetDeviceAutoUpdate("sometimes"); err == nil {
		t.Fatal("an unknown mode must be refused")
	}
	if !s.EffectiveAutoUpdate(true).On {
		t.Fatal("nothing set: on")
	}
	if err := s.SaveSyncSettings(SyncSettingsCache{AutoUpdate: bp(false)}); err != nil {
		t.Fatal(err)
	}
	if e := s.EffectiveAutoUpdate(true); e.On || e.Source != "account setting (website)" {
		t.Fatalf("account off: %+v", e)
	}
	if err := s.SetDeviceAutoUpdate(DeviceAlways); err != nil {
		t.Fatal(err)
	}
	if e := s.EffectiveAutoUpdate(true); !e.On || e.Device != DeviceAlways {
		t.Fatalf("device always: %+v", e)
	}
	if e := s.EffectiveAutoUpdate(false); e.On || !e.PolicyOff {
		t.Fatalf("policy off must win: %+v", e)
	}
	if err := s.SetDeviceAutoUpdate(DeviceNever); err != nil || s.DeviceAutoUpdate() != DeviceNever {
		t.Fatal("never not stored")
	}
	if err := s.SetDeviceAutoUpdate(DeviceAccount); err != nil || s.DeviceAutoUpdate() != DeviceAccount {
		t.Fatal("account must remove the override")
	}
	// a damaged file means no override
	_ = os.WriteFile(s.dataPath(deviceAutoFile), []byte("garbage"), 0o600)
	if s.DeviceAutoUpdate() != DeviceAccount {
		t.Fatal("garbage must read as no override")
	}
}

func TestPendingUpdate(t *testing.T) {
	d := t.TempDir()
	s := &State{Env: paths.Env{Home: d, ConfigDir: d + "/c", DataDir: d + "/d"}}
	if s.LoadPendingUpdate("1.0.0") != nil {
		t.Fatal("nothing recorded")
	}
	if err := s.SetPendingUpdate(&PendingUpdate{Version: "1.2.0", CheckedAt: 5}); err != nil {
		t.Fatal(err)
	}
	if p := s.LoadPendingUpdate("1.0.0"); p == nil || p.Version != "1.2.0" {
		t.Fatalf("pending: %+v", p)
	}
	// installed (or newer): the stale record is ignored
	if s.LoadPendingUpdate("1.2.0") != nil || s.LoadPendingUpdate("1.3.0") != nil {
		t.Fatal("a record that is not newer than the running version must not show")
	}
	if err := s.SetPendingUpdate(nil); err != nil || s.LoadPendingUpdate("1.0.0") != nil {
		t.Fatal("clear failed")
	}
	if err := s.SetPendingUpdate(nil); err != nil {
		t.Fatal("clearing twice must not fail")
	}
}
