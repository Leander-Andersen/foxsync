package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"foxsync/internal/api"
	"foxsync/internal/engine"
)

type memToken struct{ t string }

func (m *memToken) Load() (string, error) { return m.t, nil }
func (m *memToken) Save(t string) error   { m.t = t; return nil }
func (m *memToken) Lock() (func(), error) { return func() {}, nil }

// adminServer answers the token exchange and hands every other request to h.
func adminServer(t *testing.T, h http.HandlerFunc) *engine.Engine {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/token" {
			w.Write([]byte(`{"access_token":"fsa_` + strings.Repeat("a", 43) + `","refresh_token":"fsr_` + strings.Repeat("b", 43) + `","expires_in":900}`))
			return
		}
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	base, err := api.ParseServer(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return &engine.Engine{API: api.New(base, &memToken{"fsr_" + strings.Repeat("c", 43)})}
}

func runList(e *engine.Engine, run func(context.Context, *engine.Engine, []string, *bytes.Buffer) error, args ...string) (string, error) {
	var out bytes.Buffer
	err := run(context.Background(), e, args, &out)
	return out.String(), err
}

func accounts(ctx context.Context, e *engine.Engine, a []string, out *bytes.Buffer) error {
	return cmdAdminAccounts(ctx, e, a, out)
}

func audit(ctx context.Context, e *engine.Engine, a []string, out *bytes.Buffer) error {
	return cmdAdminAudit(ctx, e, a, out)
}

func TestAdminAccountsSearchesPagesAndKeepsTheTerminalSafe(t *testing.T) {
	var asked []string
	e := adminServer(t, func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Path+"?"+r.URL.RawQuery)
		if r.URL.Query().Get("cursor") == "" {
			w.Write([]byte(`{"accounts":[{"id":"A1","name":"Kari \u001b[2J\u202eÅs","identities":["kari@example.org","k@example.org"],"device_count":3,"used_bytes":1024,"limit_bytes":2048,"disabled_at":null}],"next_cursor":"c1","total":2}`))
			return
		}
		w.Write([]byte(`{"accounts":[{"id":"A2","name":"Ola","identities":[],"disabled_at":5}],"next_cursor":null,"total":2}`))
	})
	out, err := runList(e, accounts, "kari", "ås", "--state", "active", "--limit", "1")
	if err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || asked[0] != "/api/admin/accounts?limit=1&q=kari+%C3%A5s&sort=name&state=active" {
		t.Fatalf("asked %v", asked)
	}
	if strings.ContainsAny(out, "\x1b\u202e") || !strings.Contains(out, "kari@example.org +1") || !strings.Contains(out, "1 KB of 2 KB") || !strings.Contains(out, "1 of 2 accounts") {
		t.Fatalf("%q", out)
	}
	out, err = runList(e, accounts, "--all")
	if err != nil || !strings.Contains(out, "disabled") || !strings.Contains(out, "2 accounts") || strings.Contains(out, "--all") {
		t.Fatalf("%v %q", err, out)
	}
	out, err = runList(e, accounts, "--all", "--json")
	if err != nil || !strings.Contains(out, `"A2"`) || !strings.Contains(out, `"A1"`) || !strings.Contains(out, `"total": 2`) {
		t.Fatalf("%v %q", err, out)
	}
}

func TestAdminAuditSendsItsFilters(t *testing.T) {
	var asked []string
	e := adminServer(t, func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.RawQuery)
		if r.URL.Query().Get("before") == "" {
			w.Write([]byte(`{"entries":[{"at":1,"actor_email":"device:D1","actor_name":"DESKTOP","action":"device.revoke","label":"Computer removed","target":"D2","target_name":"laptop","target_account_name":"Kari"}],"next_before":"B1","total":10000,"total_more":true}`))
			return
		}
		w.Write([]byte(`{"entries":[{"at":1,"actor_email":"a@example.org","action":"something.old","target":"x"}],"next_before":null,"total":2}`))
	})
	out, err := runList(e, audit, "--action", "device.revoke,account.disable", "--person", "kari", "--since", "7d")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"action=device.revoke%2Caccount.disable", "person=kari", "from=", "limit=50"} {
		if !strings.Contains(asked[0], want) {
			t.Fatalf("asked %s, want %s", asked[0], want)
		}
	}
	for _, want := range []string{"computer DESKTOP", "Computer removed", "laptop (Kari)", "1 of more than 10000 lines"} {
		if !strings.Contains(out, want) {
			t.Fatalf("%q, want %q", out, want)
		}
	}
	out, err = runList(e, audit, "--all")
	if err != nil || !strings.Contains(out, "something.old") || !strings.Contains(out, "2 lines") {
		t.Fatalf("%v %q", err, out)
	}
}

func TestAdminListsSayWhatIsWrong(t *testing.T) {
	status, code := 403, "forbidden"
	e := adminServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		w.Write([]byte(`{"error":"` + code + `"}`))
	})
	if _, err := runList(e, accounts); err == nil || !strings.Contains(err.Error(), "not an administrator's") {
		t.Fatal(err)
	}
	status, code = 404, "not_found"
	if _, err := runList(e, audit); err == nil || !strings.Contains(err.Error(), "too old") {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--limit", "0"}, {"--limit", "201"}, {"--state", "x"}, {"--sort", "x"}, {"--nothing"}} {
		var ee *exitError
		if _, err := runList(e, accounts, args...); !errors.As(err, &ee) || ee.code != 2 {
			t.Fatalf("%v: %v", args, err)
		}
	}
	for _, v := range []string{"", "x", "0d", "-1h", "7w"} {
		if _, err := since(v); err == nil {
			t.Fatalf("since %q", v)
		}
	}
	var ee *exitError
	if _, err := runList(e, accounts, "-h"); !errors.As(err, &ee) || ee.code != 0 || !strings.Contains(ee.msg, "-state") {
		t.Fatalf("help: %v", err)
	}
}
