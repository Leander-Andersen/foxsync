package discover

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"foxsync/internal/platform"
)

// InUse reports whether a browser currently has the profile open (DESIGN section 6.3): the
// "lock" symlink points at "<host>+<pid>" with a live pid on this host, or a foreign host holds
// it (treated as in use, conservatively), or ".parentlock" is held by another process (fcntl).
func InUse(dir string) (bool, string) {
	if root := ChromiumRootOf(dir); root != "" {
		return ChromiumInUse(root)
	}
	if target, err := os.Readlink(filepath.Join(dir, "lock")); err == nil {
		// a Flatpak writes the pid of its sandbox, so a lock of this host is stale once the app certainly does not run
		if inUse, why := lockTarget(target); inUse && !(localLock(target) && flatpakNotRunning(dir)) {
			return true, why
		}
	}
	for _, name := range []string{".parentlock", "parent.lock"} {
		if held, err := platform.FileHeld(filepath.Join(dir, name)); err == nil && held {
			return true, name + " is locked"
		}
	}
	return false, ""
}

func lockTarget(target string) (bool, string) {
	i := strings.LastIndexByte(target, '+')
	if i < 0 {
		return false, ""
	}
	// Firefox writes "<ip>:+<pid>" (e.g. "127.0.1.1:+3465344"); older builds wrote "<host>+<pid>".
	host := strings.TrimSuffix(target[:i], ":")
	pid, err := strconv.Atoi(target[i+1:])
	if err != nil || pid <= 0 {
		return false, ""
	}
	if !isLocalHost(host) {
		return true, "lock held from another host (" + host + ")"
	}
	if platform.PidAlive(pid) {
		return true, fmt.Sprintf("lock held by live pid %d", pid)
	}
	return false, "" // stale lock left behind by a crash
}

// localLock says a Firefox "lock" target names this host.
func localLock(target string) bool {
	host, _, _ := strings.Cut(target, "+")
	return isLocalHost(strings.TrimSuffix(host, ":"))
}

func isLocalHost(host string) bool {
	ip := net.ParseIP(host)
	if ip == nil {
		hn, _ := os.Hostname()
		return host == hn || host == "localhost"
	}
	if ip.IsLoopback() {
		return true
	}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if ipn, ok := a.(*net.IPNet); ok && ipn.IP.Equal(ip) {
			return true
		}
	}
	// Names the machine's own hostname resolves to via /etc/hosts. Never a DNS lookup: the pure-Go
	// resolver can spend tens of seconds on timeouts, and this runs for every profile.
	return hostsHas(ip)
}

func hostsHas(ip net.IP) bool {
	hn, err := os.Hostname()
	if err != nil {
		return false
	}
	b, err := os.ReadFile("/etc/hosts")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(b), "\n") {
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		f := strings.Fields(line)
		if len(f) < 2 || !net.ParseIP(f[0]).Equal(ip) {
			continue
		}
		for _, n := range f[1:] {
			if strings.EqualFold(n, hn) {
				return true
			}
		}
	}
	return false
}
