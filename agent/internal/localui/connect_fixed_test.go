package localui

import (
	"strings"
	"testing"
	"time"
)

// An administrator's address is told to the pages as fixed, so that they grey it out.
func TestConnectFixedAddress(t *testing.T) {
	srv, stop := start(t, time.Hour)
	defer stop()
	srv.Opt.Policy = func() string { return "https://sync.example.org" }
	for q, want := range map[string]string{"/local-api/connect-to?server=sync.example.org": `"admin":true`, "/local-api/setup": `"server_fixed":true`} {
		resp, body := do(t, srv, "GET", q, map[string]string{"Authorization": "Bearer " + srv.Token}, "")
		if resp.StatusCode != 200 || !strings.Contains(body, want) {
			t.Errorf("%s: %d %s", q, resp.StatusCode, body)
		}
	}
}
