// Package localui serves the profile manager GUI on 127.0.0.1 (`foxsync ui`). It is the LOCAL
// backend of the one SPA: it can decrypt content because it runs on an enrolled device, and it
// talks to the Worker only with this device's token (never with admin routes).
//
// Defence: loopback bind, a random per-run bearer token on every /local-api request, a strict Host
// check (DNS rebinding), an Origin / Sec-Fetch-Site check on state-changing requests, no CORS,
// a restrictive CSP, and an idle timeout.
package localui

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"foxsync/internal/engine"
	"foxsync/internal/selfrepair"
	"foxsync/internal/service"
	"foxsync/internal/state"
)

type Options struct {
	Port    int           // 0 = random
	Idle    time.Duration // exit after this long without a request (0 = 60 min)
	Version string
	Commit  string
	// Exe is the path this program was started from, for the health check ("" = the running executable).
	Exe string
	// Update checks the signed release on the server (nil = not available). The result is cached by the server.
	Update func(ctx context.Context) (map[string]any, error)
	// Install runs what `foxsync update` runs (nil = not available); it writes the same lines to out.
	Install func(ctx context.Context, out io.Writer) error
	Assets  fs.FS // the built SPA (index.html at the root)
	// BinaryReplaced (nil = never) says the program file on disk is no longer the running image (an update was
	// installed). The server then exits once no job runs, after a short grace period so a page that just ran the
	// install can still read its result; the next `foxsync gui` / tray click starts the new version.
	BinaryReplaced func() bool
	Log            io.Writer
	// Token (64 hex characters) resumes the session of a server that handed over to this one after an update, so
	// a browser tab that already holds it keeps working. "" = a fresh random token.
	Token string
	// Handover starts the replacement server (same port, same session) after this one has shut down because its
	// program file was replaced or because an update asked for a restart. nil = just exit (the next start runs
	// the new version, and an open tab has to be reopened).
	Handover func(port int) error
	// EnsureDaemon (nil = never) starts the background sync when it is not running. It is called once when the
	// server starts and again when the first-run setup finishes; it must be quick, idempotent and must not block.
	EnsureDaemon func()
	// EnsureDesktop (nil = never) installs the application-menu entry when it is missing (once, at start).
	EnsureDesktop func()
	// EnableService (nil = not available) does what `foxsync install-service` does and starts the background sync;
	// it also clears the owner's "removed on purpose" mark. Behind the Settings page's "Turn background sync back on".
	EnableService func() error
	// SignIn and SetSignIn (nil outside Windows): starting foxsync at sign-in is the person's answer.
	SignIn    func() service.SignIn
	SetSignIn func(bool) error
	// Uninstall (nil = not available) removes foxsync from this computer, like `foxsync uninstall`.
	Uninstall func(ctx context.Context, forget bool, log func(string)) (any, error)
	// Policy is the server an administrator set for this computer (default setup.PolicyServer).
	Policy func() string
	// InstallFor is set on a starter without an own copy (DESIGN section 102.4): it installs foxsync for this person from
	// server and opens the installed program.
	InstallFor func(ctx context.Context, server string, log func(string)) error
	// SelfRepair checks every point of this person's foxsync and puts it right (Linux and macOS; DESIGN section 114).
	SelfRepair func(ctx context.Context, log func(string)) []selfrepair.Point
	// Computer says what the page of Repair and Remove offers.
	Computer func() ComputerInfo
	// Repair says why InstallFor repairs: the person has a foxsync of their own that cannot be used ("" none).
	Repair string
	// OpenEngine builds the engine (default engine.Open); replaced in tests.
}

type Server struct {
	St    *state.State
	Opt   Options
	Token string

	ln      net.Listener
	srv     *http.Server
	mu      sync.Mutex
	lastReq time.Time

	removing  bool // an uninstall runs or is done: this server starts nothing again
	removed   bool // it is done: only its result is served, until the page says goodbye
	forgotten bool // it also deleted the settings and keys

	launch launchCodes
	eng    engineCache
	onb    *engine.Onboarding
	jobs   *jobStore
	addq   addQueue             // the "Add to browser" queue (addqueue.go)
	addRun func(*addItem) error // test seam: replaces the engine call of one queued add
	opMu   sync.Mutex           // one mutating operation at a time

	updMu         sync.Mutex
	updCache      map[string]any
	updAt         time.Time
	stopC         chan struct{}
	stopOnce      sync.Once
	replacedSince time.Time
	handover      bool // the shutdown is an update restart: hand the port and session to the new program
	handedOver    bool
	peerStop      bool // another foxsync program asked this server to stop: its successor may still need the session file
}

// New creates the server and binds 127.0.0.1.
func New(st *state.State, o Options) (*Server, error) {
	if o.Idle <= 0 {
		o.Idle = 60 * time.Minute
	}
	if o.Log == nil {
		o.Log = io.Discard
	}
	tokHex := o.Token
	if !ValidToken(tokHex) {
		tok := make([]byte, 32)
		if _, err := rand.Read(tok); err != nil {
			return nil, err
		}
		tokHex = hex.EncodeToString(tok)
	}
	ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", o.Port))
	if err != nil {
		return nil, err
	}
	s := &Server{St: st, Opt: o, Token: tokHex, ln: ln, lastReq: time.Now(), jobs: newJobStore(), stopC: make(chan struct{}), onb: engine.NewOnboarding(st)}
	s.srv = &http.Server{Handler: s.handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 2 * time.Minute, IdleTimeout: 2 * time.Minute}
	return s, nil
}

// ValidToken says whether t has the shape of a session token (64 lowercase hex characters).
func ValidToken(t string) bool {
	if len(t) != 64 {
		return false
	}
	for _, c := range t {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// KeepSession reports that the session file must stay when Run returns: the replacement server has been started
// (or is about to be, by the program that asked this one to stop) and reads port and token from it.
func (s *Server) KeepSession() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.handedOver || s.peerStop
}

func (s *Server) markStop(handover bool) {
	s.mu.Lock()
	s.peerStop = true
	if handover {
		s.handover = true
	}
	s.mu.Unlock()
}

func (s *Server) Port() int { return s.ln.Addr().(*net.TCPAddr).Port }

// URL is the address kept in the 0600 session file for the owner's own tools (the token rides in the
// fragment). It is never given to a browser: see LaunchURL.
func (s *Server) URL() string { return fmt.Sprintf("http://127.0.0.1:%d/#t=%s", s.Port(), s.Token) }

func (s *Server) logf(f string, a ...any) { fmt.Fprintf(s.Opt.Log, f+"\n", a...) }

// starterMay are the requests besides reading that a page of the computer-wide program makes.
var starterMay = map[string]bool{"/local-api/connect-to/install": true, "/local-api/launch": true, "/local-api/shutdown": true, "/local-api/restart": true}

// Run serves until ctx is done or the idle timeout fires, then shuts down gracefully.
func (s *Server) Run(ctx context.Context) error {
	errc := make(chan error, 1)
	go func() { errc <- s.srv.Serve(s.ln) }()
	if f := s.Opt.EnsureDaemon; f != nil {
		go f() // a computer that is set up but whose background sync is not running gets it started
	}
	if f := s.Opt.EnsureDesktop; f != nil {
		go f()
	}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var reason string
loop:
	for {
		select {
		case <-ctx.Done():
			reason = "stopped"
			break loop
		case <-s.stopC:
			reason = "restart requested"
			break loop
		case err := <-errc:
			if !errors.Is(err, http.ErrServerClosed) {
				return err
			}
			return nil
		case <-tick.C:
			s.mu.Lock()
			idle := time.Since(s.lastReq)
			s.mu.Unlock()
			s.mu.Lock()
			removing := s.removing
			s.mu.Unlock()
			if !removing && s.Opt.BinaryReplaced != nil && s.Opt.BinaryReplaced() {
				if s.replacedSince.IsZero() {
					s.replacedSince = time.Now()
				}
				if time.Since(s.replacedSince) > replacedGrace && !s.busy() {
					reason = "the foxsync program file was replaced; the next start runs the new version"
					s.mu.Lock()
					s.handover = true
					s.mu.Unlock()
					break loop
				}
			}
			if idle > s.Opt.Idle && !s.busy() {
				reason = fmt.Sprintf("idle for %s", s.Opt.Idle)
				break loop
			}
		}
	}
	s.logf("foxsync ui: shutting down (%s)", reason)
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := s.srv.Shutdown(sctx)
	s.onb.Stop()
	s.jobs.wait(5 * time.Second)
	s.mu.Lock()
	handover := s.handover
	s.mu.Unlock()
	if handover && s.Opt.Handover != nil {
		if herr := s.Opt.Handover(s.Port()); herr != nil {
			s.logf("foxsync ui: could not start the replacement server: %v", herr)
		} else {
			s.mu.Lock()
			s.handedOver = true
			s.mu.Unlock()
			s.logf("foxsync ui: handed over to the new program on port %d", s.Port())
		}
	}
	return err
}

// replacedGrace: how long a server keeps answering after it noticed that its program file was replaced.
const replacedGrace = 15 * time.Second

// Stop asks Run to shut down gracefully (jobs finish first).
func (s *Server) Stop() { s.stopOnce.Do(func() { close(s.stopC) }) }

func (s *Server) touch() {
	s.mu.Lock()
	s.lastReq = time.Now()
	s.mu.Unlock()
}

func (s *Server) hostOK(h string) bool {
	p := s.Port()
	return h == fmt.Sprintf("127.0.0.1:%d", p) || h == fmt.Sprintf("localhost:%d", p)
}

func (s *Server) originOK(o string) bool {
	p := s.Port()
	return o == fmt.Sprintf("http://127.0.0.1:%d", p) || o == fmt.Sprintf("http://localhost:%d", p)
}

func (s *Server) handler() http.Handler {
	mux := http.NewServeMux()
	s.routes(mux)
	static := http.FileServerFS(s.Opt.Assets)
	mux.HandleFunc("GET /ui-config.json", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"mode": "local", "version": s.Opt.Version})
	})
	// the owner's own tools (foxsync update, gui, tray) ask a server that runs an older version to make room
	s.signInRoutes(mux)
	mux.HandleFunc("POST /local-api/shutdown", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"ok": true})
		go func() { time.Sleep(200 * time.Millisecond); s.markStop(false); s.Stop() }()
	})
	// an update installed by another process: leave, and come back as the new version on the same port and session
	mux.HandleFunc("POST /local-api/restart", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"ok": true})
		go func() { time.Sleep(200 * time.Millisecond); s.markStop(true); s.Stop() }()
	})
	// a page that stays open in a hidden tab (it does not poll) says so now and then, so the idle timeout
	// does not end the server underneath it; the request itself counts as activity (/local-api/ touches)
	mux.HandleFunc("GET /local-api/ping", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"ok": true})
	})
	mux.HandleFunc("POST /local-api/launch", s.launchHandler)
	mux.HandleFunc("POST /local-api/uninstall", s.uninstall)
	mux.HandleFunc("GET /local-api/computer", s.computer)
	mux.Handle("GET /", static)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		if !s.hostOK(r.Host) { // DNS rebinding: the Host of a rebound page is its own name
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		if r.URL.Path == "/local-api/exchange" {
			s.exchange(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/local-api/") {
			if !s.tokenOK(r) {
				writeErr(w, 401, "unauthorized", "Missing or wrong access token. Open foxsync again from the application menu (Start menu on Windows) or the tray icon (command: foxsync gui)")
				return
			}
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				if o := r.Header.Get("Origin"); o != "" && !s.originOK(o) {
					writeErr(w, 403, "bad_origin", "Cross-site request refused.")
					return
				}
				if sf := r.Header.Get("Sec-Fetch-Site"); sf != "" && sf != "same-origin" && sf != "none" {
					writeErr(w, 403, "bad_origin", "Cross-site request refused.")
					return
				}
				if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
					writeErr(w, 415, "bad_content_type", "JSON required.")
					return
				}
				r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
			}
			// the computer-wide program changes nothing of a person's foxsync: it installs one
			if s.Opt.InstallFor != nil && r.Method != http.MethodGet && r.Method != http.MethodHead && !starterMay[r.URL.Path] && !s.starterAlso(r.URL.Path) {
				writeErr(w, 400, "not_installed", "Install foxsync for your account first.")
				return
			}
			s.touch()
			if s.gone() && r.URL.Path != "/local-api/shutdown" && !strings.HasPrefix(r.URL.Path, "/local-api/jobs/") {
				writeErr(w, 410, "removed", "foxsync was removed from this computer.")
				return
			}
		} else if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) tokenOK(r *http.Request) bool {
	const p = "Bearer "
	a := r.Header.Get("Authorization")
	if !strings.HasPrefix(a, p) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a[len(p):]), []byte(s.Token)) == 1
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{"error": apiError{code, msg}})
}

func readBody(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("bad request body: %w", err)
	}
	return nil
}
