package localui

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"foxsync/internal/state"
)

// The long-lived session token never goes into a browser command line or the browser's history. What
// is opened is http://127.0.0.1:<port>/#c=<launch code>: a random code that works once and for a
// minute. The page exchanges it by POST /local-api/exchange for the session token and keeps that in
// sessionStorage; the fragment is removed right away. A code that ends up in an argv, a history row
// or a screenshot is dead by the time anybody can use it.

// LaunchTTL is how long a launch code works.
var LaunchTTL = 60 * time.Second

// LaunchCopyTTL is how long a code asked for with ?ttl=long works: the link of "Copy link to foxsync" is pasted
// into another browser by hand, which takes longer than the automatic open. The client only picks between the two
// fixed lifetimes; it can never name a duration.
var LaunchCopyTTL = 5 * time.Minute

type launchCodes struct {
	mu sync.Mutex
	m  map[string]time.Time
	// order lists the codes in the order they were made (it may hold codes already used or expired), so that the
	// cap evicts the oldest one.
	order []string
}

// NewLaunchCode makes a one-time launch code (128 random bits, valid for LaunchTTL).
func (s *Server) NewLaunchCode() string { return s.newLaunchCode(LaunchTTL) }

func (s *Server) newLaunchCode(ttl time.Duration) string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err) // no randomness: nothing safe to do
	}
	code := hex.EncodeToString(b)
	now := time.Now()
	s.launch.mu.Lock()
	defer s.launch.mu.Unlock()
	if s.launch.m == nil {
		s.launch.m = map[string]time.Time{}
	}
	for c, exp := range s.launch.m { // forget the expired ones
		if now.After(exp) {
			delete(s.launch.m, c)
		}
	}
	for len(s.launch.m) >= 64 && len(s.launch.order) > 0 { // never grow without bound: the oldest code goes
		c := s.launch.order[0]
		s.launch.order = s.launch.order[1:]
		delete(s.launch.m, c)
	}
	if len(s.launch.order) > 256 { // forget the codes that are gone
		live := s.launch.order[:0:0]
		for _, c := range s.launch.order {
			if _, ok := s.launch.m[c]; ok {
				live = append(live, c)
			}
		}
		s.launch.order = live
	}
	s.launch.m[code] = now.Add(ttl)
	s.launch.order = append(s.launch.order, code)
	return code
}

// takeLaunchCode consumes a code: true exactly once, and only before it expires.
func (s *Server) takeLaunchCode(code string) bool {
	s.launch.mu.Lock()
	defer s.launch.mu.Unlock()
	exp, ok := s.launch.m[code]
	if !ok {
		return false
	}
	delete(s.launch.m, code)
	return time.Now().Before(exp)
}

// LaunchURL is the address to open in a browser: one-time code, no token. route (e.g. "/devices") makes
// the page open that view.
func (s *Server) LaunchURL(route string) string {
	u := fmt.Sprintf("http://127.0.0.1:%d/#c=%s", s.Port(), s.NewLaunchCode())
	if route != "" {
		u += "&go=" + route
	}
	return u
}

// launch is POST /local-api/launch (bearer token): a fresh launch code for `foxsync gui`, the tray, ...
func (s *Server) launchHandler(w http.ResponseWriter, r *http.Request) {
	ttl := LaunchTTL
	if r.URL.Query().Get("ttl") == "long" {
		ttl = LaunchCopyTTL
	}
	writeJSON(w, 200, map[string]any{"code": s.newLaunchCode(ttl)})
}

// exchange is POST /local-api/exchange {code}: the page trades its launch code for the session token. It
// is the one /local-api route without a bearer token (the code is the credential), so it insists on a
// same-origin browser request.
func (s *Server) exchange(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return true
	}
	if o := r.Header.Get("Origin"); o == "" || !s.originOK(o) {
		writeErr(w, 403, "bad_origin", "Cross-site request refused.")
		return true
	}
	if sf := r.Header.Get("Sec-Fetch-Site"); sf != "" && sf != "same-origin" {
		writeErr(w, 403, "bad_origin", "Cross-site request refused.")
		return true
	}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		writeErr(w, 415, "bad_content_type", "JSON required.")
		return true
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	var req struct {
		Code string `json:"code"`
	}
	if err := readBody(r, &req); err != nil || len(req.Code) != 32 || !s.takeLaunchCode(req.Code) {
		writeErr(w, 401, "bad_code", "This link was already used or has expired. Open foxsync again from the application menu (Start menu on Windows) or the tray icon (command: foxsync gui)")
		return true
	}
	s.touch()
	writeJSON(w, 200, map[string]any{"token": s.Token})
	return true
}

// LaunchURL asks the running GUI server of this user (see EnsureServer) for a fresh one-time address and
// returns it. route may be "". It never falls back to an address with the session token in it.
func LaunchURL(ctx context.Context, st *state.State, route string) (string, error) {
	return launchURL(ctx, st, route, false)
}

// LaunchURLLong is LaunchURL with the longer code lifetime (LaunchCopyTTL), for a link that is copied and pasted.
func LaunchURLLong(ctx context.Context, st *state.State, route string) (string, error) {
	return launchURL(ctx, st, route, true)
}

func launchURL(ctx context.Context, st *state.State, route string, long bool) (string, error) {
	sess, err := st.LoadUISession()
	if err != nil {
		return "", err
	}
	u, err := url.Parse(sess.URL)
	if err != nil || u.Host == "" {
		return "", errors.New("bad session address")
	}
	path := "/local-api/launch"
	if long {
		path += "?ttl=long"
	}
	resp, err := sessionCall(sess, "POST", path, 5*time.Second)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var v struct {
		Code string `json:"code"`
	}
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&v) != nil || len(v.Code) != 32 {
		return "", errors.New("the GUI server did not hand out a launch code")
	}
	out := "http://" + u.Host + "/#c=" + v.Code
	if route != "" {
		out += "&go=" + route
	}
	return out, nil
}
