//go:build !windows

package release

import "time"

func Replaced(exe string) bool { return replaced("/proc/self/exe", exe, time.Now()) }
