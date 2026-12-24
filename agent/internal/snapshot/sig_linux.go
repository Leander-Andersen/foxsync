//go:build linux

package snapshot

import (
	"io/fs"
	"syscall"
)

// sigOf takes the fingerprint of a file from its lstat result.
func sigOf(fi fs.FileInfo) (FileSig, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return FileSig{}, false
	}
	return FileSig{Dev: uint64(st.Dev), Ino: uint64(st.Ino), Size: st.Size, MTimeNs: st.Mtim.Nano(), CTimeNs: st.Ctim.Nano(), Mode: uint32(fi.Mode())}, true
}

const lateTimes = false // the time of a file changes with each write

// fileSig is the fingerprint of the file at abs, whose lstat result is fi.
func fileSig(_ string, fi fs.FileInfo) (FileSig, bool) { return sigOf(fi) }

// SameMode says whether a file has the permissions a restore would give it.
func SameMode(sig FileSig, want fs.FileMode) bool { return fs.FileMode(sig.Mode).Perm() == want }
