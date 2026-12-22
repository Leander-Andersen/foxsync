package doctor

import (
	"io/fs"

	"golang.org/x/sys/windows"
)

func freeSpace(dir string) (int64, bool) {
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, false
	}
	var free uint64
	if windows.GetDiskFreeSpaceEx(p, &free, nil, nil) != nil {
		return 0, false
	}
	return int64(free), true
}

// The temporary folder is the user's own.
func ownedByUser(fs.FileInfo) bool { return true }
