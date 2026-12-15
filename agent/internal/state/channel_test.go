package state

import (
	"os"
	"testing"

	"foxsync/internal/paths"
)

func sp(s string) *string { return &s }

func TestResolveChannelPrecedence(t *testing.T) {
	cases := []struct {
		name    string
		device  string
		account *string
		want    string
		source  string
	}{
		{"default is main", ChannelAccount, nil, "main", "default"},
		{"account beta", ChannelAccount, sp("beta"), "beta", "account default"},
		{"account main", ChannelAccount, sp("main"), "main", "account default"},
		{"device beta beats account main", ChannelBeta, sp("main"), "beta", "this computer"},
		{"device main beats account beta", ChannelMain, sp("beta"), "main", "this computer"},
		{"device beta beats default", ChannelBeta, nil, "beta", "this computer"},
		{"device account follows the account", ChannelAccount, sp("beta"), "beta", "account default"},
		{"an unknown account value is not set", ChannelAccount, sp("nightly"), "main", "default"},
		{"an unknown device value is not an override", "nightly", sp("beta"), "beta", "account default"},
	}
	for _, c := range cases {
		r := ResolveChannel(c.device, c.account)
		if r.Name != c.want || r.Source != c.source {
			t.Errorf("%s: got %+v", c.name, r)
		}
	}
}

func TestDeviceChannelFileAndEffective(t *testing.T) {
	d := t.TempDir()
	s := &State{Env: paths.Env{Home: d, ConfigDir: d + "/c", DataDir: d + "/d"}}
	if s.DeviceChannel() != ChannelAccount || s.EffectiveChannel().Name != "main" {
		t.Fatal("default must follow the account, which defaults to main")
	}
	if err := s.SetDeviceChannel("nightly"); err == nil {
		t.Fatal("an unknown mode must be refused")
	}
	if err := s.SaveSyncSettings(SyncSettingsCache{UpdateChannel: sp("beta")}); err != nil {
		t.Fatal(err)
	}
	if e := s.EffectiveChannel(); e.Name != "beta" || e.Source != "account default" {
		t.Fatalf("%+v", e)
	}
	if err := s.SetDeviceChannel("main"); err != nil {
		t.Fatal(err)
	}
	if e := s.EffectiveChannel(); e.Name != "main" || e.Source != "this computer" || s.DeviceChannel() != "main" {
		t.Fatalf("%+v", e)
	}
	if err := s.SetDeviceChannel(ChannelAccount); err != nil {
		t.Fatal(err)
	}
	if s.DeviceChannel() != ChannelAccount || s.EffectiveChannel().Name != "beta" {
		t.Fatal("back to the account default")
	}
	// a damaged file is no override
	if err := os.WriteFile(s.dataPath(deviceChannelFile), []byte("garbage\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if s.DeviceChannel() != ChannelAccount {
		t.Fatal("damaged file must count as no override")
	}
}

func TestChannelDescribe(t *testing.T) {
	c := ResolveChannel(ChannelBeta, nil)
	if got := c.Describe(false, ""); got != "beta (this computer)" {
		t.Fatal(got)
	}
	if got := ResolveChannel(ChannelAccount, sp("main")).Describe(false, ""); got != "main (account default)" {
		t.Fatal(got)
	}
	if got := c.Describe(true, "0.11.0-b.2"); got != "locked by the administrator to 0.11.0-b.2" {
		t.Fatal(got)
	}
}
