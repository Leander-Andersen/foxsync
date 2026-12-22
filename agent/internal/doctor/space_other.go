//go:build !linux && !windows

package doctor

import "io/fs"

func freeSpace(string) (int64, bool) { return 0, false }

func ownedByUser(fs.FileInfo) bool { return false }
