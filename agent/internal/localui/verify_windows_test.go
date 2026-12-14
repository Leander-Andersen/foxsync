//go:build windows

package localui

import (
	"bufio"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

// Another program of the same user listening on the session's port (here a PowerShell TcpListener) is not ours: the
// token and the page are not handed to it, even when the session file names that program's pid.
func TestAnotherProgramOnThePortIsNotOurs(t *testing.T) {
	ps := `$l=[Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback,0);$l.Start();[Console]::Out.WriteLine($l.LocalEndpoint.Port);[Console]::Out.Flush();Start-Sleep 30`
	c := exec.Command("powershell", "-NoProfile", "-Command", ps)
	out, err := c.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Process.Kill(); _ = c.Wait() }()
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatalf("port %q", line)
	}
	if ours(sessFor(port, c.Process.Pid)) {
		t.Fatal("PowerShell's listener was taken for a foxsync GUI server")
	}
	// with the program check relaxed, the real owner (same user, holds the port) passes: the other checks do work
	old := exeLooksOurs
	exeLooksOurs = func(string) bool { return true }
	defer func() { exeLooksOurs = old }()
	if !ours(sessFor(port, c.Process.Pid)) {
		t.Fatal("the owner of the port was refused with the program check relaxed")
	}
}
