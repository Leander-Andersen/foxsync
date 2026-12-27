package localui

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"foxsync/internal/state"
)

func start(t *testing.T, idle time.Duration) (*Server, func()) {
	t.Helper()
	t.Setenv("FOXSYNC_HOME", t.TempDir())
	st, err := state.Open()
	if err != nil {
		t.Fatal(err)
	}
	assets := fstest.MapFS{"index.html": {Data: []byte("<!doctype html><title>x</title>")}}
	srv, err := New(st, Options{Idle: idle, Version: "test", Assets: assets})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()
	return srv, func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("server did not shut down")
		}
	}
}

func do(t *testing.T, srv *Server, method, path string, hdr map[string]string, body string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(method, fmt.Sprintf("http://127.0.0.1:%d%s", srv.Port(), path), strings.NewReader(body))
	for k, v := range hdr {
		if k == "Host" {
			req.Host = v
			continue
		}
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func TestBindsLoopbackOnly(t *testing.T) {
	srv, stop := start(t, 0)
	defer stop()
	if !strings.HasPrefix(srv.ln.Addr().String(), "127.0.0.1:") {
		t.Fatalf("listening on %s", srv.ln.Addr())
	}
	if len(srv.Token) != 64 {
		t.Fatalf("token length %d", len(srv.Token))
	}
	if !strings.HasSuffix(srv.URL(), "/#t="+srv.Token) {
		t.Fatal(srv.URL())
	}
}

func TestSecurityHeadersAndStatic(t *testing.T) {
	srv, stop := start(t, 0)
	defer stop()
	resp, body := do(t, srv, "GET", "/", nil, "")
	if resp.StatusCode != 200 || !strings.Contains(body, "<title>x</title>") {
		t.Fatalf("static: %d %q", resp.StatusCode, body)
	}
	h := resp.Header
	if !strings.HasPrefix(h.Get("Content-Security-Policy"), "default-src 'self'") || h.Get("X-Frame-Options") != "DENY" || h.Get("Cache-Control") != "no-store" {
		t.Fatalf("headers: %v", h)
	}
	if h.Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("CORS header present")
	}
	resp, body = do(t, srv, "GET", "/ui-config.json", nil, "")
	if resp.StatusCode != 200 || !strings.Contains(body, `"mode":"local"`) {
		t.Fatalf("ui-config: %d %q", resp.StatusCode, body)
	}
}

func TestTokenRequired(t *testing.T) {
	srv, stop := start(t, 0)
	defer stop()
	bearer := func(tok string) map[string]string { return map[string]string{"Authorization": "Bearer " + tok} }
	for name, hdr := range map[string]map[string]string{
		"none":     nil,
		"wrong":    bearer(strings.Repeat("0", 64)),
		"prefix":   bearer(srv.Token[:63]),
		"suffix":   bearer(srv.Token + "0"),
		"basic":    {"Authorization": "Basic " + srv.Token},
		"in query": nil,
	} {
		path := "/local-api/status"
		if name == "in query" {
			path += "?token=" + srv.Token
		}
		if resp, _ := do(t, srv, "GET", path, hdr, ""); resp.StatusCode != 401 {
			t.Errorf("%s: status %d, want 401", name, resp.StatusCode)
		}
	}
	for _, p := range []string{"/local-api/overview", "/local-api/local-profiles", "/local-api/log", "/local-api/jobs/abc", "/local-api/conflicts"} {
		if resp, _ := do(t, srv, "GET", p, nil, ""); resp.StatusCode != 401 {
			t.Errorf("%s without token: %d", p, resp.StatusCode)
		}
	}
	resp, body := do(t, srv, "GET", "/local-api/status", bearer(srv.Token), "")
	if resp.StatusCode != 200 || !strings.Contains(body, `"enrolled":false`) {
		t.Fatalf("with token: %d %q", resp.StatusCode, body)
	}
	// an unenrolled device gets a clear error, not a crash
	resp, body = do(t, srv, "GET", "/local-api/overview", bearer(srv.Token), "")
	if resp.StatusCode != 412 || !strings.Contains(body, "not_enrolled") {
		t.Fatalf("overview unenrolled: %d %q", resp.StatusCode, body)
	}
}

func TestHostCheckStopsDNSRebinding(t *testing.T) {
	srv, stop := start(t, 0)
	defer stop()
	auth := map[string]string{"Authorization": "Bearer " + srv.Token}
	for _, host := range []string{"evil.example", fmt.Sprintf("evil.example:%d", srv.Port()), fmt.Sprintf("127.0.0.1:%d", srv.Port()+1), "127.0.0.1", "localhost", fmt.Sprintf("127.0.0.1.evil.example:%d", srv.Port()), fmt.Sprintf("[::1]:%d", srv.Port())} {
		for _, p := range []string{"/", "/ui-config.json", "/local-api/status"} {
			h := map[string]string{"Host": host, "Authorization": auth["Authorization"]}
			if resp, _ := do(t, srv, "GET", p, h, ""); resp.StatusCode != 403 {
				t.Errorf("Host %q %s: status %d, want 403", host, p, resp.StatusCode)
			}
		}
	}
	for _, host := range []string{fmt.Sprintf("127.0.0.1:%d", srv.Port()), fmt.Sprintf("localhost:%d", srv.Port())} {
		if resp, _ := do(t, srv, "GET", "/local-api/status", map[string]string{"Host": host, "Authorization": auth["Authorization"]}, ""); resp.StatusCode != 200 {
			t.Errorf("Host %q: %d, want 200", host, resp.StatusCode)
		}
	}
}

func TestOriginCheckOnStateChangingRequests(t *testing.T) {
	srv, stop := start(t, 0)
	defer stop()
	port := srv.Port()
	base := func() map[string]string {
		return map[string]string{"Authorization": "Bearer " + srv.Token, "Content-Type": "application/json"}
	}
	post := func(mod func(map[string]string)) int {
		h := base()
		mod(h)
		resp, _ := do(t, srv, "POST", "/local-api/rename", h, `{"logical_id":"x","name":"y"}`)
		return resp.StatusCode
	}
	for name, mod := range map[string]func(map[string]string){
		"evil origin":      func(h map[string]string) { h["Origin"] = "https://evil.example" },
		"null origin":      func(h map[string]string) { h["Origin"] = "null" },
		"other port":       func(h map[string]string) { h["Origin"] = fmt.Sprintf("http://127.0.0.1:%d", port+1) },
		"https same host":  func(h map[string]string) { h["Origin"] = fmt.Sprintf("https://127.0.0.1:%d", port) },
		"cross-site fetch": func(h map[string]string) { h["Sec-Fetch-Site"] = "cross-site" },
		"same-site fetch":  func(h map[string]string) { h["Sec-Fetch-Site"] = "same-site" },
	} {
		if c := post(mod); c != 403 {
			t.Errorf("%s: status %d, want 403", name, c)
		}
	}
	if c := post(func(h map[string]string) { h["Content-Type"] = "text/plain" }); c != 415 {
		t.Errorf("text/plain: %d, want 415", c)
	}
	if c := post(func(h map[string]string) {
		delete(h, "Authorization")
		h["Origin"] = fmt.Sprintf("http://127.0.0.1:%d", port)
	}); c != 401 {
		t.Errorf("no token: %d, want 401", c)
	}
	// good origin reaches the handler (unenrolled device: 412)
	if c := post(func(h map[string]string) {
		h["Origin"] = fmt.Sprintf("http://localhost:%d", port)
		h["Sec-Fetch-Site"] = "same-origin"
	}); c != 412 {
		t.Errorf("good origin: %d, want 412", c)
	}
	// static files accept GET only
	if resp, _ := do(t, srv, "POST", "/", map[string]string{"Content-Type": "application/json"}, "{}"); resp.StatusCode != 405 {
		t.Errorf("POST /: %d", resp.StatusCode)
	}
}

func TestIdleShutdown(t *testing.T) {
	t.Setenv("FOXSYNC_HOME", t.TempDir())
	st, _ := state.Open()
	srv, err := New(st, Options{Idle: 1500 * time.Millisecond, Assets: fstest.MapFS{"index.html": {Data: []byte("x")}}})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- srv.Run(context.Background()) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("did not exit when idle")
	}
}

func TestMapErr(t *testing.T) {
	for _, c := range []struct {
		err  error
		code string
		http int
	}{
		{errNotEnrolled, "not_enrolled", 412},
		{errLocked, "locked", 423},
		{bad("x"), "bad_request", 400},
	} {
		if st, e := mapErr(c.err); st != c.http || e.Code != c.code {
			t.Errorf("%v -> %d %s", c.err, st, e.Code)
		}
	}
}

// every 0.5.0 route (sync all, profile management, settings) sits behind the same token / Origin / content checks
func TestNewRoutesAreProtected(t *testing.T) {
	srv, stop := start(t, 0)
	defer stop()
	port := srv.Port()
	posts := []string{"/local-api/sync-all", "/local-api/profiles/create", "/local-api/profiles/copy", "/local-api/profiles/delete", "/local-api/settings-copy/preview", "/local-api/settings-copy/apply", "/local-api/unlink", "/local-api/settings", "/local-api/settings/device-auto-update", "/local-api/settings/device-update-channel", "/local-api/settings/trash-days", "/local-api/shutdown", "/local-api/update/install", "/local-api/use-local", "/local-api/make-current", "/local-api/bring-back"}
	gets := []string{"/local-api/profile-roots", "/local-api/settings"}
	for _, p := range posts {
		auth := map[string]string{"Authorization": "Bearer " + srv.Token, "Content-Type": "application/json"}
		if r, _ := do(t, srv, "POST", p, map[string]string{"Content-Type": "application/json", "Origin": fmt.Sprintf("http://127.0.0.1:%d", port)}, "{}"); r.StatusCode != 401 {
			t.Errorf("%s without token: %d", p, r.StatusCode)
		}
		evil := map[string]string{"Authorization": auth["Authorization"], "Content-Type": "application/json", "Origin": "https://evil.example"}
		if r, _ := do(t, srv, "POST", p, evil, "{}"); r.StatusCode != 403 {
			t.Errorf("%s evil origin: %d", p, r.StatusCode)
		}
		cs := map[string]string{"Authorization": auth["Authorization"], "Content-Type": "application/json", "Sec-Fetch-Site": "cross-site"}
		if r, _ := do(t, srv, "POST", p, cs, "{}"); r.StatusCode != 403 {
			t.Errorf("%s cross-site: %d", p, r.StatusCode)
		}
		tp := map[string]string{"Authorization": auth["Authorization"], "Content-Type": "text/plain", "Origin": fmt.Sprintf("http://127.0.0.1:%d", port)}
		if r, _ := do(t, srv, "POST", p, tp, "{}"); r.StatusCode != 415 {
			t.Errorf("%s text/plain: %d", p, r.StatusCode)
		}
		// a GET on a POST-only route is not routed to the handler
		if r, _ := do(t, srv, "GET", p, map[string]string{"Authorization": auth["Authorization"]}, ""); r.StatusCode == 200 && p != "/local-api/settings" {
			t.Errorf("GET %s answered 200", p)
		}
	}
	for _, p := range gets {
		if r, _ := do(t, srv, "GET", p, nil, ""); r.StatusCode != 401 {
			t.Errorf("GET %s without token: %d", p, r.StatusCode)
		}
	}
}
