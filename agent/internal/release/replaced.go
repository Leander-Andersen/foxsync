package release

import (
	"os"
	"time"
)

// settle is how long a replacement file must have been left alone before a running process believes it is
// complete (a build or copy that is still writing it would otherwise be run half-written).
const settle = time.Second

// Replaced (replaced_unix.go, replaced_windows.go) reports whether the file at exe is no longer the file this process was started from, i.e. the binary
// was replaced on disk (foxsync update, --rollback, a rebuild) while it keeps running the old image. It compares
// /proc/self/exe (the running image, still reachable after the path was replaced) with the file at exe; a missing,
// empty or non-executable file at exe, or one modified within the last second, does not count (replacement is in
// progress). Cheap enough to call on every daemon tick.
// On Windows there is no /proc/self/exe; replaced_windows.go compares the program file with a snapshot taken at start.

func replaced(self, exe string, now time.Time) bool {
	if exe == "" {
		return false
	}
	a, err := os.Stat(self)
	if err != nil {
		return false
	}
	b, err := os.Stat(exe)
	if err != nil || !b.Mode().IsRegular() || b.Size() == 0 || b.Mode().Perm()&0o111 == 0 {
		return false
	}
	if os.SameFile(a, b) {
		return false
	}
	return now.Sub(b.ModTime()) >= settle
}

// fileSnap identifies a file by size and modification time (what a program replaced on disk changes).
type fileSnap struct {
	size int64
	mod  time.Time
}

func snapOf(name string) (fileSnap, bool) {
	fi, err := os.Stat(name)
	if err != nil || !fi.Mode().IsRegular() {
		return fileSnap{}, false
	}
	return fileSnap{fi.Size(), fi.ModTime()}, true
}

// changedSince is the Windows rule: the program file at exe differs from the snapshot taken when this process
// started, is not empty, and has been left alone for the settle time (a copy that is still being written does not count).
func changedSince(start fileSnap, exe string, now time.Time) bool {
	cur, ok := snapOf(exe)
	if !ok || cur.size == 0 {
		return false
	}
	if cur == start {
		return false
	}
	return now.Sub(cur.mod) >= settle
}
