package localui

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"foxsync/internal/state"
)

func ask(t *testing.T, srv *Server, query string) connectView {
	t.Helper()
	resp, body := do(t, srv, "GET", "/local-api/connect-to"+query, map[string]string{"Authorization": "Bearer " + srv.Token}, "")
	var v connectView
	if resp.StatusCode != 200 || json.Unmarshal([]byte(body), &v) != nil {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	return v
}

func TestTheLinkQuestionSavesAndContactsNothing(t *testing.T) {
	srv, stop := start(t, time.Hour)
	defer stop()
	srv.Opt.Policy = func() string { return "" }
	for query, want := range map[string]connectView{
		"?server=sync.example.org":            {State: "ask", Host: "sync.example.org", Domain: "example.org"},
		"?server=sync.example.org%3A8443":     {State: "ask", Host: "sync.example.org:8443", Domain: "example.org"},
		"?server=localhost":                   {State: "bad"},
		"?server=user%40example.org":          {State: "bad"},
		"?server=https%3A%2F%2Fa.example.org": {State: "bad"},
		"?bad=1":                              {State: "bad"},
		"":                                    {State: "bad"},
	} {
		if got := ask(t, srv, query); got != want {
			t.Errorf("%s: %+v", query, got)
		}
	}
	if cfg, err := srv.St.LoadConfig(); err != nil || cfg.Server != "" {
		t.Fatal("the address was saved", cfg.Server, err)
	}
	if info := srv.onb.Info(); info.Server != "" {
		t.Fatal("the server was contacted", info.Server)
	}
}

func TestTheLinkOnAConnectedComputer(t *testing.T) {
	srv, stop := start(t, time.Hour)
	defer stop()
	srv.Opt.Policy = func() string { return "" }
	if _, err := srv.St.UpdateConfig(func(c *state.Config) error { c.Server, c.DeviceID = "https://a.example.org", "d1"; return nil }); err != nil {
		t.Fatal(err)
	}
	if v := ask(t, srv, "?server=a.example.org"); v.State != "same" {
		t.Fatalf("%+v", v)
	}
	if v := ask(t, srv, "?server=b.example.org"); v.State != "other" || v.Current != "a.example.org" || v.Host != "b.example.org" {
		t.Fatalf("%+v", v)
	}
}

func TestPolicyWinsOverALinkAndOverTyping(t *testing.T) {
	srv, stop := start(t, time.Hour)
	defer stop()
	srv.Opt.Policy = func() string { return "https://work.example.org" }
	if v := ask(t, srv, "?server=other.example.org"); v.State != "policy" || v.Current != "work.example.org" {
		t.Fatalf("%+v", v)
	}
	if v := ask(t, srv, "?server=work.example.org"); v.State != "ask" {
		t.Fatalf("%+v", v)
	}
	r, body := do(t, srv, "GET", "/local-api/setup", map[string]string{"Authorization": "Bearer " + srv.Token}, "")
	var setupState struct {
		Server string `json:"server"`
	}
	if r.StatusCode != 200 || json.Unmarshal([]byte(body), &setupState) != nil || setupState.Server != "https://work.example.org" {
		t.Fatal("the walkthrough does not start with the administrator's address", body)
	}
}

func TestOnlyAStarterInstalls(t *testing.T) {
	srv, stop := start(t, time.Hour)
	defer stop()
	srv.Opt.Policy = func() string { return "" }
	got := make(chan string, 4)
	install := func(_ context.Context, server string, _ func(string)) error { got <- server; return nil }
	call := func(server string) (int, string) {
		resp, b := do(t, srv, "POST", "/local-api/connect-to/install", map[string]string{"Authorization": "Bearer " + srv.Token,
			"Content-Type": "application/json", "Origin": "http://" + srv.ln.Addr().String()}, `{"server":"`+server+`"}`)
		return resp.StatusCode, b
	}
	if code, b := call("sync.example.org"); code != http.StatusConflict {
		t.Fatal("installed although no starter", code, b)
	}
	srv.Opt.InstallFor = install
	resp, b := do(t, srv, "POST", "/local-api/setup/start", map[string]string{"Authorization": "Bearer " + srv.Token,
		"Content-Type": "application/json", "Origin": "http://" + srv.ln.Addr().String()}, `{"server":"https://a.example.org"}`)
	if resp.StatusCode != 400 || srv.onb.Info().Server != "" {
		t.Fatal("the computer-wide program set something up", resp.StatusCode, b)
	}
	if v := ask(t, srv, ""); v.State != "ask" || v.Host != "" || !v.Install {
		t.Fatalf("%+v", v)
	}
	if code, _ := call("http://evil.example.org"); code != 400 {
		t.Fatal("plain http", code)
	}
	srv.Opt.Policy = func() string { return "https://work.example.org" }
	if code, _ := call("sync.example.org"); code != 400 {
		t.Fatal("against the policy", code)
	}
	if v := ask(t, srv, ""); v.Host != "work.example.org" {
		t.Fatalf("%+v", v)
	}
	if code, b := call("work.example.org"); code != 202 {
		t.Fatal(code, b)
	}
	select {
	case s := <-got:
		if s != "https://work.example.org" {
			t.Fatal(s)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("not installed")
	}
}
