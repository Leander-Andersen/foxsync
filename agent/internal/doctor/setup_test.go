package doctor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"foxsync/internal/platform"
	"foxsync/internal/state"
)

func TestAddressesAndStarter(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "foxsync")
	os.WriteFile(exe, []byte("x"), 0o755)
	connected := &state.Config{Server: "https://a.example.org", DeviceID: "d"}
	for _, c := range []struct {
		policy, installer string
		cfg               *state.Config
		want              string
	}{
		{"", "", connected, ""},
		{"https://a.example.org", "", connected, "pass install.policy_server"},
		{"https://b.example.org", "", connected, "warn install.policy_server"},
		{"http://b.example.org", "", nil, "warn install.policy_server"},
		{"", "ftp://x", nil, "warn install.installer_server"},
		{"", "https://a.example.org", nil, ""},
	} {
		r := &run{env: &Env{Exe: exe, PolicyServer: func() string { return c.policy }, InstallerServer: func() string { return c.installer }}}
		r.checkAddresses(c.cfg)
		var got []string
		for _, x := range r.out {
			got = append(got, strings.ToLower(string(x.Status))+" "+x.ID)
		}
		if strings.Join(got, ",") != c.want {
			t.Errorf("%+v: %q", c, got)
		}
	}
	os.WriteFile(filepath.Join(dir, platform.SystemMarker), nil, 0o644)
	r := &run{env: &Env{Exe: exe, PolicyServer: func() string { return "" }, InstallerServer: func() string { return "" }}}
	r.checkAddresses(nil)
	if len(r.out) != 1 || r.out[0].ID != "install.starter" {
		t.Errorf("%+v", r.out)
	}
}
