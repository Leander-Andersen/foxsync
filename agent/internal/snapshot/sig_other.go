//go:build !linux && !windows

package snapshot

import "io/fs"

const lateTimes = false

// sigOf: without a reliable inode/ctime there is no fingerprint, so nothing is ever reused.
func sigOf(fs.FileInfo) (FileSig, bool) { return FileSig{}, false }

func fileSig(string, fs.FileInfo) (FileSig, bool) { return FileSig{}, false }

// SameMode says whether a file has the permissions a restore would give it.
func SameMode(sig FileSig, want fs.FileMode) bool { return fs.FileMode(sig.Mode).Perm() == want }
