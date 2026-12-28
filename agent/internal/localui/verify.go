package localui

import (
	"bufio"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"foxsync/internal/platform"
	"foxsync/internal/state"
)

// exeLooksOurs says whether the executable of the process that owns the GUI server is a foxsync
// binary. A variable so tests (which run as a test binary) can relax it.
var exeLooksOurs = func(exe string) bool {
	exe = strings.TrimSuffix(exe, " (deleted)") // replaced by an update while it runs
	return strings.HasPrefix(filepath.Base(exe), "foxsync")
}

// ours reports whether the server named by a (possibly stale) session file really is a foxsync GUI
// server of this user: its pid is alive and owned by this user, runs a foxsync binary, and holds the
// listening socket of the session's port. A different local user (or process) that grabbed the port
// after a crash fails these checks, so its address is never handed to the browser and the token is
// never sent to it. On Windows the TCP table and the process token answer the same questions (verify_windows.go), and
// any doubt says no. Elsewhere without /proc it cannot tell and says yes.
func ours(sess *state.UISession) bool {
	if runtime.GOOS == "windows" {
		return oursWindows(sess)
	}
	if _, err := os.Stat("/proc/self"); err != nil {
		return true // neither Linux nor Windows: cannot tell
	}
	if sess.PID <= 1 {
		return false
	}
	u, err := url.Parse(sess.URL)
	if err != nil {
		return false
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port <= 0 || port > 65535 {
		return false
	}
	dir := fmt.Sprintf("/proc/%d", sess.PID)
	fi, err := os.Stat(dir)
	if err != nil {
		return false
	}
	if !platform.OwnedByMe(fi) {
		return false
	}
	exe, err := os.Readlink(dir + "/exe")
	if err != nil || !exeLooksOurs(exe) {
		return false
	}
	inodes := listeningInodes(port)
	if len(inodes) == 0 {
		return false
	}
	fds, err := os.ReadDir(dir + "/fd")
	if err != nil {
		return false
	}
	for _, fd := range fds {
		l, err := os.Readlink(dir + "/fd/" + fd.Name())
		if err != nil || !strings.HasPrefix(l, "socket:[") {
			continue
		}
		if inodes[strings.TrimSuffix(strings.TrimPrefix(l, "socket:["), "]")] {
			return true
		}
	}
	return false
}

// listeningInodes returns the socket inodes that listen on 127.0.0.1:port (or any address) in /proc/net/tcp{,6}.
func listeningInodes(port int) map[string]bool {
	out := map[string]bool{}
	want := fmt.Sprintf(":%04X", port)
	for _, f := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		fh, err := os.Open(f)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(fh)
		sc.Scan() // header
		for sc.Scan() {
			fs := strings.Fields(sc.Text())
			// sl local_address rem_address st tx:rx tr:when retrnsmt uid timeout inode
			if len(fs) < 10 || fs[3] != "0A" || !strings.HasSuffix(fs[1], want) {
				continue
			}
			out[fs[9]] = true
		}
		fh.Close()
	}
	return out
}

// installerMoved: Windows Installer renames a running program to <drive>:\Config.Msi\<name>.rbf when it installs over
// it, and the process is then reported under that name. Only Windows Installer writes in that folder. A server from
// before an upgrade is still this person's foxsync, and has to be closed.
func installerMoved(img string) bool {
	p := strings.ToLower(img)
	return len(p) > 3 && p[1] == ':' && strings.HasPrefix(p[2:], `\config.msi\`) && strings.HasSuffix(p, ".rbf") && strings.Count(p, `\`) == 2
}
