package localui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"foxsync/internal/platform"
	"foxsync/internal/state"
)

// This file lets `foxsync gui`, the tray and the app-menu entry share one running GUI server instead of
// starting a new one every time. `foxsync ui` records its address (with its per-run token) in the data
// dir (0600, same trust as the keyring); EnsureServer reuses it while it answers, else starts a detached
// `foxsync ui --no-open`.

// Alive reports whether the GUI server named by the session answers with its token.
func Alive(sess *state.UISession) bool {
	u, err := url.Parse(sess.URL)
	if err != nil || u.Scheme != "http" || (u.Hostname() != "127.0.0.1") || u.Port() == "" {
		return false
	}
	tok := strings.TrimPrefix(u.Fragment, "t=")
	if len(tok) != 64 {
		return false
	}
	if !ours(sess) { // a stale file whose port someone else now answers on
		return false
	}
	req, err := http.NewRequest("GET", "http://"+u.Host+"/local-api/status", nil)
	if err != nil {
		return false
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	c := &http.Client{Timeout: 1500 * time.Millisecond, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == 200
}

// ExpectVersion is the version of the program that calls EnsureServer (set by main). A running GUI server of
// another version is replaced: after an update the old server would otherwise keep serving old code.
var ExpectVersion string

func sessionCall(sess *state.UISession, method, path string, timeout time.Duration) (*http.Response, error) {
	u, err := url.Parse(sess.URL)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Port() == "" {
		return nil, errors.New("bad session address")
	}
	if !ours(sess) {
		return nil, errors.New("the session file does not name a foxsync server of this user")
	}
	tok := strings.TrimPrefix(u.Fragment, "t=")
	req, err := http.NewRequest(method, "http://"+u.Host+path, strings.NewReader("{}"))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://"+u.Host)
	c := &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return c.Do(req)
}

// serverVersion is the version the running server reports ("" when unknown).
func serverVersion(sess *state.UISession) string {
	resp, err := sessionCall(sess, "GET", "/local-api/status", 1500*time.Millisecond)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	var v struct {
		Version string `json:"version"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&v)
	return v.Version
}

// stopServer asks the server of sess to shut down and waits for it; a server that does not answer to that is
// ended by the pid in the session file (never our own).
func stopServer(sess *state.UISession) {
	if resp, err := sessionCall(sess, "POST", "/local-api/shutdown", 3*time.Second); err == nil {
		resp.Body.Close()
	}
	for i := 0; i < 80 && Alive(sess); i++ {
		time.Sleep(100 * time.Millisecond)
	}
	if Alive(sess) && sess.PID > 1 && sess.PID != os.Getpid() {
		_ = platform.RequestClose(sess.PID)
		for i := 0; i < 30 && Alive(sess); i++ {
			time.Sleep(100 * time.Millisecond)
		}
	}
}

// ParseSession returns the port and token a session file names (ok=false when they do not look right).
func ParseSession(sess *state.UISession) (port int, token string, ok bool) {
	u, err := url.Parse(sess.URL)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" {
		return 0, "", false
	}
	p, err := strconv.Atoi(u.Port())
	if err != nil || p <= 0 || p > 65535 {
		return 0, "", false
	}
	tok := strings.TrimPrefix(u.Fragment, "t=")
	if !ValidToken(tok) {
		return 0, "", false
	}
	return p, tok, true
}

// Quit stops a running window server, when there is one.
func Quit(st *state.State) {
	if sess, err := st.LoadUISession(); err == nil && sess.PID != os.Getpid() && Alive(sess) {
		stopServer(sess)
	}
}

// Retire asks a running GUI server to restart after an update, so that it runs the new version on the same
// port and session (an open tab reconnects by itself). A server too old to know that exits instead. The server
// that is running this very update (the GUI's Install button) is left alone: it notices the replaced file
// itself once its job is done.
func Retire(st *state.State) {
	sess, err := st.LoadUISession()
	if err != nil || sess.PID == os.Getpid() || !Alive(sess) {
		return
	}
	resp, err := sessionCall(sess, "POST", "/local-api/restart", 3*time.Second)
	if err != nil {
		return
	}
	code := resp.StatusCode
	resp.Body.Close()
	if code == http.StatusNotFound || code == http.StatusMethodNotAllowed { // an older server
		if resp, err := sessionCall(sess, "POST", "/local-api/shutdown", 3*time.Second); err == nil {
			resp.Body.Close()
		}
	}
}

// EnsureServer returns the address of a running GUI server, starting one (detached, from exe) when none
// answers. extraArgs are appended to `ui --no-open`.
func EnsureServer(ctx context.Context, st *state.State, exe string, extraArgs ...string) (string, error) {
	// one at a time: several links or clicks at once must not start several servers
	unlock, err := st.InstanceLock("ui-start.lock", 30*time.Second, func() bool { return ctx.Err() != nil })
	if err != nil {
		return "", fmt.Errorf("start the GUI server: %w", err)
	}
	defer unlock()
	resume := false
	if sess, err := st.LoadUISession(); err == nil && Alive(sess) {
		// the computer-wide program's page and a person's own foxsync never serve for each other
		if sess.Starter == platform.Starter(exe) && (ExpectVersion == "" || serverVersion(sess) == ExpectVersion) {
			return sess.URL, nil
		}
		resume = true
		stopServer(sess) // it runs another version or kind of program than this one: replace it, on the same port and session
	}
	if !filepath.IsAbs(exe) { // not a "/" prefix: C:\... on Windows (the tray could not open the GUI there)
		return "", errors.New("need the absolute path of the foxsync binary")
	}
	args := []string{"ui", "--no-open"}
	if resume {
		args = append(args, "--resume") // keeps the session file: the new server reads port + token from it
	} else {
		_ = os.Remove(st.Env.DataDir + "/ui-session.json") // stale
	}
	cmd := exec.Command(exe, append(args, extraArgs...)...)
	cmd.Stdin, cmd.Stdout = nil, nil
	if lf, err := os.OpenFile(st.Env.DataDir+"/ui.log", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err == nil {
		cmd.Stderr = lf
		defer lf.Close()
	}
	platform.Detach(cmd)
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("start the GUI server: %w", err)
	}
	pid := cmd.Process.Pid
	go func() { _ = cmd.Wait() }()
	for i := 0; i < 100; i++ {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
		if sess, err := st.LoadUISession(); err == nil && sess.PID == pid && Alive(sess) {
			return sess.URL, nil
		}
	}
	_ = cmd.Process.Kill() // nothing is left running that nobody can reach
	return "", errors.New("the GUI server did not start; see ui.log in the foxsync data directory")
}

// NoBrowser is the opt-out for every place that would start a browser (xdg-open): FOXSYNC_NO_BROWSER set
// to anything but empty or 0. The address is printed instead. Tests and CI set it.
func NoBrowser() bool {
	v := os.Getenv("FOXSYNC_NO_BROWSER")
	return v != "" && v != "0"
}

// HasDisplay reports whether a graphical session looks available (so xdg-open can show something).
func HasDisplay() bool {
	if NoBrowser() {
		return false
	}
	return hasDisplay()
}

// Open opens target in the default browser, whether or not there is a display to be seen.
func Open(target string) error { return openURL(target) }

// OpenBrowser opens url with xdg-open, detached. It returns false (and does nothing) without a display
// or without xdg-open; the caller then prints the address.
func OpenBrowser(target string) bool {
	if NoBrowser() || !HasDisplay() {
		return false
	}
	return Open(target) == nil
}
