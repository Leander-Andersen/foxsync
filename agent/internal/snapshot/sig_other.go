//go:build !linux

package snapshot

import "io/fs"

// sigOf: without a reliable inode/ctime there is no fingerprint, so nothing is ever reused.
func sigOf(fs.FileInfo) (FileSig, bool) { return FileSig{}, false }
