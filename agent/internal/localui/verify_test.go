package localui

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"

	"foxsync/internal/state"
)

// a stand-in for another user's (or another program's) server that answers 200 to anything
func squatter(t *testing.T) (port int) {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"version":"x"}`)) })}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	return l.Addr().(*net.TCPAddr).Port
}

func sessFor(port, pid int) *state.UISession {
	return &state.UISession{URL: fmt.Sprintf("http://127.0.0.1:%d/#t=%s", port, strings.Repeat("a", 64)), PID: pid}
}

func TestStaleSessionPointingAtAnotherListenerIsNotOurs(t *testing.T) {
	port := squatter(t)
	// 1. the pid in the file is long gone / not a foxsync binary: the squatter is not handed out
	if Alive(sessFor(port, 0)) || Alive(sessFor(port, 1)) {
		t.Fatal("pid 0/1 accepted")
	}
	if Alive(sessFor(port, os.Getpid())) {
		t.Fatal("a process that is not a foxsync binary was accepted (the test binary is not named foxsync)")
	}
	// 2. the exe looks fine and the pid is alive, but that process does not hold the listening socket
	old := exeLooksOurs
	exeLooksOurs = func(string) bool { return true }
	defer func() { exeLooksOurs = old }()
	c := exec.Command("sleep", "30")
	if err := c.Start(); err != nil {
		t.Skip("no sleep")
	}
	defer func() { _ = c.Process.Kill(); _ = c.Wait() }()
	if Alive(sessFor(port, c.Process.Pid)) {
		t.Fatal("a live pid of ours that does not own the port was accepted")
	}
	// 3. sanity: the process that does own the socket passes once the exe check is relaxed
	if !Alive(sessFor(port, os.Getpid())) {
		t.Fatal("the real owner was refused")
	}
}
