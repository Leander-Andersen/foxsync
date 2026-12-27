package diag

import (
	"errors"
	"syscall"

	"golang.org/x/sys/windows"
)

// Windows error numbers os and syscall do not name.
func osCode(err error) (Code, bool) {
	var n syscall.Errno
	if !errors.As(err, &n) {
		return 0, false
	}
	switch n {
	case 225, 226: // ERROR_VIRUS_INFECTED, ERROR_VIRUS_DELETED
		return CodeBlocked, true
	case 39, 112: // ERROR_HANDLE_DISK_FULL, ERROR_DISK_FULL
		return CodeDiskFull, true
	}
	return 0, false
}

func osVersion() OSVersion {
	v := windows.RtlGetVersion()
	return OSVersion{v.MajorVersion, v.MinorVersion, v.BuildNumber}
}
