//go:build !windows

package fsutil

import (
	"io/fs"
	"os"
	"syscall"
)

// ownedByMe reports whether fi belongs to the current user. Unknown owners count as mine.
func ownedByMe(fi fs.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return !ok || int(st.Uid) == os.Getuid()
}
