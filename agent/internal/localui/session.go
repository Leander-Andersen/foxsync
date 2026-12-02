package localui

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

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

// EnsureServer returns the address of a running GUI server, starting one (detached, from exe) when none
// answers. extraArgs are appended to `ui --no-open`.
func EnsureServer(ctx context.Context, st *state.State, exe string, extraArgs ...string) (string, error) {
	if sess, err := st.LoadUISession(); err == nil && Alive(sess) {
		return sess.URL, nil
	}
	if !strings.HasPrefix(exe, "/") {
		return "", errors.New("need the absolute path of the foxsync binary")
	}
	_ = os.Remove(st.Env.DataDir + "/ui-session.json") // stale
	cmd := exec.Command(exe, append([]string{"ui", "--no-open"}, extraArgs...)...)
	cmd.Stdin, cmd.Stdout = nil, nil
	if lf, err := os.OpenFile(st.Env.DataDir+"/ui.log", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err == nil {
		cmd.Stderr = lf
		defer lf.Close()
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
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
	return os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != ""
}

// OpenBrowser opens url with xdg-open, detached. It returns false (and does nothing) without a display
// or without xdg-open; the caller then prints the address.
func OpenBrowser(target string) bool {
	if NoBrowser() || !HasDisplay() {
		return false
	}
	p, err := exec.LookPath("xdg-open")
	if err != nil {
		return false
	}
	c := exec.Command(p, target)
	c.Stdin, c.Stdout, c.Stderr = nil, nil, nil
	if c.Start() != nil {
		return false
	}
	go func() { _ = c.Wait() }()
	return true
}
