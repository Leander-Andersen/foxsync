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
	st, _ := probe(file)
	return st
}

// LockHolderPID is the process that holds the flock on file (ok false: none, or this system cannot tell).
func LockHolderPID(file string) (int, bool) {
	st, pid := probe(file)
	return pid, st == LockHeld && pid > 0
}

func probe(file string) (LockState, int) {
	fi, err := os.Stat(file)
	if err != nil {
		if os.IsNotExist(err) {
			return LockFree, 0
		}
		return LockUnknown, 0
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return LockUnknown, 0
	}
	// The kernel hands the list out in pieces and finds its place again by counting lines: when other locks go away between
	// two pieces, a line is skipped (4 of 600 tries on a busy computer). So "free" is only believed after several looks.
	for range 5 {
		b, err := readProcLocks()
		if err != nil {
			return LockUnknown, 0
		}
		got, pid := parseProcLocks(string(b), uint64(st.Dev), uint64(st.Ino), func(pid int) bool { return holdsOpen(pid, fi) })
		if got != LockFree {
			return got, pid
		}
	}
	return LockFree, 0
}

var readProcLocks = func() ([]byte, error) { return os.ReadFile("/proc/locks") } // replaced in tests

// holdsOpen says whether the process has this very file open. false also when its descriptors cannot be read.
func holdsOpen(pid int, want os.FileInfo) bool {
	dir := "/proc/" + strconv.Itoa(pid) + "/fd"
	es, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range es {
		if fi, err := os.Stat(dir + "/" + e.Name()); err == nil && os.SameFile(fi, want) {
			return true
		}
	}
	return false
}

func devMajor(dev uint64) uint64 { return ((dev >> 8) & 0xfff) | ((dev >> 32) & ^uint64(0xfff)) }
func devMinor(dev uint64) uint64 { return (dev & 0xff) | ((dev >> 12) & ^uint64(0xff)) }

// parseProcLocks looks for a granted FLOCK on (dev, ino) in the text of /proc/locks. The kernel prints the device of the
// file system there, which is not always the one stat reports (btrfs subvolumes, overlayfs). An inode that matches on
// another device is therefore confirmed by looking at what the holding process has open (confirm); when that cannot be
// done the answer is LockUnknown, never LockFree.
func parseProcLocks(text string, dev, ino uint64, confirm func(pid int) bool) (LockState, int) {
	wantMaj, wantMin := devMajor(dev), devMinor(dev)
	unsure := false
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
		if e1 != nil || e2 != nil || e3 != nil || in != ino {
			continue
		}
		pid, err := strconv.Atoi(f[4])
		if err != nil {
			pid = 0
		}
		if maj == wantMaj && mnr == wantMin {
			return LockHeld, pid
		}
		if pid > 0 && confirm(pid) {
			return LockHeld, pid
		}
		unsure = true
	}
	if unsure {
		return LockUnknown, 0
	}
	return LockFree, 0
}
