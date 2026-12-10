//go:build windows

package fsutil

import "io/fs"

// ownedByMe is false on Windows: file mode bits mean nothing there (access is decided by ACLs, and the per-user
// profile folders are private to the user already), so MkdirPrivate and TightenFile leave modes alone.
func ownedByMe(fs.FileInfo) bool { return false }
