// TEMPORARY developer diagnostics — remove before the repo goes public.

package diag

import (
	"os"
	"strconv"
	"strings"
	"syscall"
)

// rssKB is the resident set size from /proc/self/statm (0 when unavailable).
func rssKB() int64 {
	b, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return 0
	}
	f := strings.Fields(string(b))
	if len(f) < 2 {
		return 0
	}
	pages, err := strconv.ParseInt(f[1], 10, 64)
	if err != nil {
		return 0
	}
	return pages * int64(os.Getpagesize()) / 1024
}

// cpuMS is the user+system CPU time of this process in milliseconds.
func cpuMS() int64 {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		return 0
	}
	tv := func(t syscall.Timeval) int64 { return int64(t.Sec)*1000 + int64(t.Usec)/1000 }
	return tv(ru.Utime) + tv(ru.Stime)
}
