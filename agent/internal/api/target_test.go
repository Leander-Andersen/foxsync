package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestUserAgentCarriesTheVersion(t *testing.T) {
	SetAgentVersion("0.11.0-b.1")
	defer SetAgentVersion("0")
	ua := UserAgent()
	if !strings.HasPrefix(ua, "foxsync-agent/0.11.0-b.1 (") || !strings.HasSuffix(ua, ")") {
		t.Fatalf("%q", ua)
	}
	SetAgentVersion("0.1.0 evil\r\nx: y")
	if strings.ContainsAny(UserAgent(), "\r\n") || !strings.HasPrefix(UserAgent(), "foxsync-agent/0.1.0evilx") {
		t.Fatalf("%q", UserAgent())
	}
}

func TestEveryRequestSendsTheUserAgentAndNotesTheTarget(t *testing.T) {
	ResetSeenTarget()
	SetAgentVersion("0.11.0")
	defer SetAgentVersion("0")
	var ua string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ua = r.Header.Get("user-agent")
		w.Header().Set("x-foxsync-target", "0.11.0-b.2")
		w.Header().Set("x-foxsync-rollback", "1")
		w.Header().Set("x-foxsync-policy-sig", "c2ln")
		w.Write([]byte("{}"))
	}))
	defer srv.Close()
	base, err := ParseServer(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	c := New(base, nil)
	if _, _, err := c.raw(context.Background(), "GET", "/api/me", nil, "", "", 1<<10); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(ua, "foxsync-agent/0.11.0 (") {
		t.Fatalf("user-agent %q", ua)
	}
	if st := SeenTarget(); st == nil || st.Version != "0.11.0-b.2" || !st.Rollback {
		t.Fatalf("%+v", st)
	}
	body, sig, err := c.PolicySigned(context.Background())
	if err != nil || string(body) != "{}" || sig != "c2ln" || !strings.HasPrefix(ua, "foxsync-agent/0.11.0 (") {
		t.Fatalf("%q %q %v %q", body, sig, err, ua)
	}
}

func TestInvalidTargetHeadersAreIgnored(t *testing.T) {
	for _, v := range []string{"", "latest", "1.2", "1.2.3.4", "1.2.3-" + strings.Repeat("x", 40), "<script>"} {
		h := http.Header{}
		h.Set("x-foxsync-target", v)
		if _, ok := ParseTarget(h); ok {
			t.Errorf("%q accepted", v)
		}
	}
	h := http.Header{}
	h.Set("x-foxsync-target", "0.11.0-b.1")
	if tg, ok := ParseTarget(h); !ok || tg.Rollback || tg.Version != "0.11.0-b.1" {
		t.Fatalf("%+v", tg)
	}
}

func TestChannelIsRememberedFromAnswersAndEchoed(t *testing.T) {
	ResetSeenTarget()
	defer ResetSeenTarget()
	var seen []string
	announce := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.URL.Path+"="+r.Header.Get("x-foxsync-channel"))
		if announce != "" {
			w.Header().Set("x-foxsync-channel", announce)
			w.Header().Set("x-foxsync-channel-source", "account")
		}
		w.Header().Set("x-foxsync-target", "0.11.0-b.2")
		w.Write([]byte("{}"))
	}))
	defer srv.Close()
	base, err := ParseServer(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	c := New(base, nil)
	get := func() {
		t.Helper()
		if _, _, err := c.raw(context.Background(), "GET", "/api/me", nil, "", "", 1<<10); err != nil {
			t.Fatal(err)
		}
	}
	get() // nothing announced yet: no header, the server uses its own channel
	if SeenChannel() != (ChannelNote{}) {
		t.Fatalf("%+v", SeenChannel())
	}
	announce = "beta"
	get() // this answer announces beta (set for the account)
	if got := SeenChannel(); got.Name != "beta" || got.Source != "account" {
		t.Fatalf("%+v", got)
	}
	announce = ""
	get()
	if _, _, err := c.PolicySigned(context.Background()); err != nil {
		t.Fatal(err)
	}
	announce = "nightly" // an unknown channel is not remembered
	get()
	want := []string{"/api/me=", "/api/me=", "/api/me=beta", "/policy=beta", "/api/me=beta"}
	if strings.Join(seen, " ") != strings.Join(want, " ") {
		t.Fatalf("got %v want %v", seen, want)
	}
	if SeenChannel().Name != "beta" {
		t.Fatalf("%+v", SeenChannel())
	}
	SetSeenChannel("main", "")
	if got := SeenChannel(); got.Name != "main" || got.Source != "server" {
		t.Fatalf("%+v", got)
	}
}

func TestParseTargetReadsTheLock(t *testing.T) {
	h := http.Header{}
	h.Set("x-foxsync-target", "0.11.0-b.1")
	if tg, ok := ParseTarget(h); !ok || tg.Locked {
		t.Fatalf("%+v", tg)
	}
	h.Set("x-foxsync-locked", "1")
	if tg, _ := ParseTarget(h); !tg.Locked {
		t.Fatal("lock not read")
	}
}
