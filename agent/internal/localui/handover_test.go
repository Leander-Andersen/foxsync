package localui

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"foxsync/internal/state"
)

func newTestServer(t *testing.T, st *state.State, o Options) *Server {
	t.Helper()
	o.Assets = fstest.MapFS{"index.html": {Data: []byte("<!doctype html><title>x</title>")}}
	o.Version = "test"
	srv, err := New(st, o)
	if err != nil {
		t.Fatal(err)
	}
	return srv
}

func TestPingKeepsTheServerAlive(t *testing.T) {
	srv, stop := start(t, 2*time.Second)
	defer stop()
	hdr := map[string]string{"Authorization": "Bearer " + srv.Token}
	for i := 0; i < 5; i++ { // 5 x 700 ms is longer than the 2 s idle limit
		time.Sleep(700 * time.Millisecond)
		if resp, _ := do(t, srv, "GET", "/local-api/ping", hdr, ""); resp.StatusCode != 200 {
			t.Fatalf("ping: %d", resp.StatusCode)
		}
	}
	if resp, _ := do(t, srv, "GET", "/local-api/ping", nil, ""); resp.StatusCode != 401 {
		t.Fatalf("ping without a token must be refused, got %d", resp.StatusCode)
	}
}

func TestRestartHandsOverSamePortAndToken(t *testing.T) {
	t.Setenv("FOXSYNC_HOME", t.TempDir())
	st, err := state.Open()
	if err != nil {
		t.Fatal(err)
	}
	handedPort := make(chan int, 1)
	a := newTestServer(t, st, Options{Handover: func(port int) error { handedPort <- port; return nil }})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	port, tok := a.Port(), a.Token

	req, _ := http.NewRequest("POST", fmt.Sprintf("http://127.0.0.1:%d/local-api/restart", port), nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("restart: %v %v", resp, err)
	}
	resp.Body.Close()
	select {
	case p := <-handedPort:
		if p != port {
			t.Fatalf("handover port %d, want %d", p, port)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no handover")
	}
	<-done
	if !a.KeepSession() {
		t.Fatal("the session file must stay for the successor")
	}
	// the successor binds the same port with the same token (the old listener is closed by now)
	b := newTestServer(t, st, Options{Port: port, Token: tok})
	defer b.ln.Close()
	if b.Port() != port || b.Token != tok {
		t.Fatalf("successor: port %d token %q", b.Port(), b.Token)
	}
	// a malformed token is never adopted
	c := newTestServer(t, st, Options{Token: "short"})
	defer c.ln.Close()
	if c.Token == "short" || !ValidToken(c.Token) {
		t.Fatalf("bad resume token was used: %q", c.Token)
	}
}

func TestShutdownWithoutHandoverKeepsNoSessionForCtrlC(t *testing.T) {
	srv, stop := start(t, time.Minute)
	stop() // context cancelled, like Ctrl+C
	if srv.KeepSession() {
		t.Fatal("a plain stop must let the process remove its session file")
	}
}

func TestEnableServiceEndpoint(t *testing.T) {
	t.Setenv("FOXSYNC_HOME", t.TempDir())
	st, err := state.Open()
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	srv := newTestServer(t, st, Options{EnableService: func() error { calls++; return nil }})
	defer srv.ln.Close()
	go srv.Run(context.Background())
	defer srv.Stop()
	hdr := map[string]string{"Authorization": "Bearer " + srv.Token, "Content-Type": "application/json"}
	if resp, body := do(t, srv, "POST", "/local-api/service/enable", hdr, "{}"); resp.StatusCode != 200 || calls != 1 {
		t.Fatalf("%d %s calls=%d", resp.StatusCode, body, calls)
	}
	if resp, _ := do(t, srv, "POST", "/local-api/service/enable", map[string]string{"Content-Type": "application/json"}, "{}"); resp.StatusCode != 401 {
		t.Fatalf("no token must be refused: %d", resp.StatusCode)
	}
	if resp, body := do(t, srv, "GET", "/local-api/status", hdr, ""); resp.StatusCode != 200 || !strings.Contains(body, `"service_optout"`) {
		t.Fatalf("status lacks service_optout: %s", body)
	}
}

func TestParseSession(t *testing.T) {
	tok := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	good := &state.UISession{URL: "http://127.0.0.1:4242/#t=" + tok, PID: 1}
	if p, k, ok := ParseSession(good); !ok || p != 4242 || k != tok {
		t.Fatalf("%d %q %v", p, k, ok)
	}
	for _, u := range []string{"http://localhost:4242/#t=" + tok, "http://127.0.0.1/#t=" + tok, "http://127.0.0.1:4242/#t=zz", "http://10.0.0.1:4242/#t=" + tok, "https://127.0.0.1:4242/#t=" + tok} {
		if _, _, ok := ParseSession(&state.UISession{URL: u}); ok {
			t.Errorf("%s must be refused", u)
		}
	}
}
