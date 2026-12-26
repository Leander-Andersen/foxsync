package localui

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestLaunchCodeIsOneTimeAndShortLived(t *testing.T) {
	srv, stop := start(t, 0)
	defer stop()
	origin := fmt.Sprintf("http://127.0.0.1:%d", srv.Port())
	hdr := map[string]string{"Origin": origin, "Content-Type": "application/json", "Sec-Fetch-Site": "same-origin"}
	post := func(h map[string]string, code string) (int, string) {
		resp, body := do(t, srv, "POST", "/local-api/exchange", h, `{"code":"`+code+`"}`)
		return resp.StatusCode, body
	}

	// the address a browser gets has a code, never the session token
	u := srv.LaunchURL("/devices")
	if !regexp.MustCompile(`^http://127\.0\.0\.1:\d+/#c=[0-9a-f]{32}&go=/devices$`).MatchString(u) || strings.Contains(u, srv.Token) {
		t.Fatalf("launch url %q", u)
	}

	code := srv.NewLaunchCode()
	// a page of another origin cannot use it, and that does not burn it
	for name, h := range map[string]map[string]string{
		"no origin":   {"Content-Type": "application/json"},
		"evil origin": {"Origin": "https://evil.example", "Content-Type": "application/json"},
		"cross-site":  {"Origin": origin, "Content-Type": "application/json", "Sec-Fetch-Site": "cross-site"},
		"not json":    {"Origin": origin, "Content-Type": "text/plain"},
	} {
		if c, _ := post(h, code); c == 200 {
			t.Fatalf("%s: exchanged", name)
		}
	}
	c, body := post(hdr, code)
	if c != 200 || !strings.Contains(body, srv.Token) {
		t.Fatalf("first exchange: %d %q", c, body)
	}
	if c, _ := post(hdr, code); c != 401 {
		t.Fatalf("second exchange of the same code: %d, want 401", c)
	}
	if c, _ := post(hdr, strings.Repeat("0", 32)); c != 401 {
		t.Fatalf("made-up code: %d", c)
	}

	// expiry
	old := LaunchTTL
	LaunchTTL = 50 * time.Millisecond
	defer func() { LaunchTTL = old }()
	late := srv.NewLaunchCode()
	time.Sleep(120 * time.Millisecond)
	if c, _ := post(hdr, late); c != 401 {
		t.Fatalf("expired code: %d, want 401", c)
	}
}

func TestLaunchEndpointNeedsTheToken(t *testing.T) {
	srv, stop := start(t, 0)
	defer stop()
	if resp, _ := do(t, srv, "POST", "/local-api/launch", map[string]string{"Content-Type": "application/json"}, "{}"); resp.StatusCode != 401 {
		t.Fatalf("launch without token: %d", resp.StatusCode)
	}
	resp, body := do(t, srv, "POST", "/local-api/launch", map[string]string{"Authorization": "Bearer " + srv.Token, "Content-Type": "application/json"}, "{}")
	if resp.StatusCode != 200 || !regexp.MustCompile(`"code":"[0-9a-f]{32}"`).MatchString(body) {
		t.Fatalf("launch: %d %q", resp.StatusCode, body)
	}
}

// ?ttl=long asks for the longer lifetime of a copied link; the code is still one-time and the endpoint needs the token.
func TestLaunchLongCodeOutlivesShortOne(t *testing.T) {
	srv, stop := start(t, 0)
	defer stop()
	oldS, oldL := LaunchTTL, LaunchCopyTTL
	LaunchTTL, LaunchCopyTTL = 50*time.Millisecond, 10*time.Minute
	defer func() { LaunchTTL, LaunchCopyTTL = oldS, oldL }()
	hdr := map[string]string{"Authorization": "Bearer " + srv.Token, "Content-Type": "application/json"}
	get := func(path string) string {
		_, body := do(t, srv, "POST", path, hdr, "{}")
		m := regexp.MustCompile(`"code":"([0-9a-f]{32})"`).FindStringSubmatch(body)
		if m == nil {
			t.Fatalf("no code: %q", body)
		}
		return m[1]
	}
	short, long := get("/local-api/launch"), get("/local-api/launch?ttl=long")
	time.Sleep(120 * time.Millisecond)
	if srv.takeLaunchCode(short) {
		t.Fatal("short code must have expired")
	}
	if !srv.takeLaunchCode(long) || srv.takeLaunchCode(long) {
		t.Fatal("long code must work exactly once")
	}
}

// At the cap the OLDEST code is evicted, not an arbitrary one.
func TestLaunchCodeCapEvictsTheOldest(t *testing.T) {
	srv, stop := start(t, 0)
	defer stop()
	var codes []string
	for i := 0; i < 70; i++ {
		codes = append(codes, srv.NewLaunchCode())
	}
	for i, c := range codes {
		got := srv.takeLaunchCode(c)
		if want := i >= 70-64; got != want {
			t.Fatalf("code %d: usable=%v, want %v", i, got, want)
		}
	}
}
