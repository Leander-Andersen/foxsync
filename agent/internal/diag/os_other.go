//go:build !windows

package diag

import "os"

func osCode(error) (Code, bool) { return 0, false }

func osVersion() OSVersion {
	b, err := os.ReadFile("/proc/sys/kernel/osrelease")
	if err != nil {
		return OSVersion{}
	}
	return ParseOSVersion(string(b))
}
