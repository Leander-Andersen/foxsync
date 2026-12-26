package state

import (
	"testing"

	"foxsync/internal/paths"
)

func TestDescribeChannel(t *testing.T) {
	cases := []struct {
		name, source string
		locked       bool
		lock, want   string
	}{
		{"main", "server", false, "", "main (server)"},
		{"beta", "server", false, "", "beta (server)"},
		{"beta", "account", false, "", "beta (set for this account by the administrator)"},
		{"main", "account", false, "", "main (set for this account by the administrator)"},
		{"beta", "server", true, "0.11.0-b.2", "locked by the administrator to 0.11.0-b.2"},
		{"", "", false, "", "not known yet (this computer follows the server)"},
		{"nightly", "server", false, "", "not known yet (this computer follows the server)"},
	}
	for _, c := range cases {
		if got := DescribeChannel(c.name, c.source, c.locked, c.lock); got != c.want {
			t.Errorf("%+v: got %q want %q", c, got, c.want)
		}
	}
}

func TestChannelTextFollowsTheTargetNote(t *testing.T) {
	d := t.TempDir()
	s := &State{Env: paths.Env{Home: d, ConfigDir: d + "/c", DataDir: d + "/d"}}
	if got := s.ChannelText(); got != "not known yet (this computer follows the server)" {
		t.Fatalf("%q", got)
	}
	if err := s.SaveTargetNote(TargetNote{Target: "0.10.9", Action: "up_to_date", Channel: "main", ChannelSource: "server"}); err != nil {
		t.Fatal(err)
	}
	if got := s.ChannelText(); got != "main (server)" {
		t.Fatalf("%q", got)
	}
}
