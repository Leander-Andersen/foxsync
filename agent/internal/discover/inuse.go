package discover

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// InUse reports whether a browser currently has the profile open (DESIGN section 6.3): the
// "lock" symlink points at "<host>+<pid>" with a live pid on this host, or a foreign host holds
// it (treated as in use, conservatively), or ".parentlock" is held by another process (fcntl).
func InUse(dir string) (bool, string) {
	if target, err := os.Readlink(filepath.Join(dir, "lock")); err == nil {
		if inUse, why := lockTarget(target); inUse {
			return true, why
		}
	}
	for _, name := range []string{".parentlock", "parent.lock"} {
		if held, err := fcntlHeld(filepath.Join(dir, name)); err == nil && held {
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
	if err := syscall.Kill(pid, 0); err == nil || err == syscall.EPERM {
		return true, fmt.Sprintf("lock held by live pid %d", pid)
	}
	return false, "" // stale lock left behind by a crash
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
	if hn, err := os.Hostname(); err == nil {
		if ips, err := net.LookupIP(hn); err == nil {
			for _, x := range ips {
				if x.Equal(ip) {
					return true
				}
			}
		}
	}
	return false
}

// fcntlHeld probes whether another process holds a POSIX write lock on the file.
func fcntlHeld(file string) (bool, error) {
	f, err := os.Open(file)
	if err != nil {
		return false, err
	}
	defer f.Close()
	fl := syscall.Flock_t{Type: syscall.F_WRLCK, Whence: 0, Start: 0, Len: 0}
	if err := syscall.FcntlFlock(f.Fd(), syscall.F_GETLK, &fl); err != nil {
		return false, err
	}
	return fl.Type != syscall.F_UNLCK, nil
}
