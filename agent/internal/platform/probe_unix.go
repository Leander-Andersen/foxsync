//go:build !windows

package platform

import (
	"os"
	"strconv"
	"strings"
	"syscall"
)

// ProbeLock says whether a process holds the flock on file WITHOUT taking it: taking it, even for an instant, can make a
// program that is starting right now believe another copy runs and quit. On Linux the kernel lists every flock in
// /proc/locks with the device and inode of its file; elsewhere the answer is LockUnknown. A file that does not exist is
// not created: nobody can hold it.
func ProbeLock(file string) LockState {
	fi, err := os.Stat(file)
	if err != nil {
		if os.IsNotExist(err) {
			return LockFree
		}
		return LockUnknown
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return LockUnknown
	}
	b, err := os.ReadFile("/proc/locks")
	if err != nil {
		return LockUnknown
	}
	return parseProcLocks(string(b), uint64(st.Dev), uint64(st.Ino))
}

func devMajor(dev uint64) uint64 { return ((dev >> 8) & 0xfff) | ((dev >> 32) & ^uint64(0xfff)) }
func devMinor(dev uint64) uint64 { return (dev & 0xff) | ((dev >> 12) & ^uint64(0xff)) }

// parseProcLocks looks for a granted FLOCK on (dev, ino) in the text of /proc/locks.
func parseProcLocks(text string, dev, ino uint64) LockState {
	wantMaj, wantMin := devMajor(dev), devMinor(dev)
	for _, line := range strings.Split(text, "\n") {
		f := strings.Fields(line)
		if len(f) < 6 || f[1] == "->" || f[1] != "FLOCK" { // a "->" line is a process waiting for the lock
			continue
		}
		id := strings.Split(f[5], ":") // major:minor (hex) : inode (decimal)
		if len(id) != 3 {
			continue
		}
		maj, e1 := strconv.ParseUint(id[0], 16, 64)
		mnr, e2 := strconv.ParseUint(id[1], 16, 64)
		in, e3 := strconv.ParseUint(id[2], 10, 64)
		if e1 == nil && e2 == nil && e3 == nil && in == ino && maj == wantMaj && mnr == wantMin {
			return LockHeld
		}
	}
	return LockFree
}
