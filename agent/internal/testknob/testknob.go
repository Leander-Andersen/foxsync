// Package testknob lets the e2e scripts shorten fixed waits (poll intervals, retry delays). A knob is
// honoured only when FOXSYNC_TEST=1 is set in the environment as well, which only scripts/e2e-lib.sh
// does; in production neither variable exists and every default is used unchanged.
package testknob

import (
	"os"
	"strconv"
	"time"
)

// Millis returns the value of the environment variable name (milliseconds) as a duration when test
// mode is on and the value is a positive integer; def otherwise.
func Millis(name string, def time.Duration) time.Duration {
	if os.Getenv("FOXSYNC_TEST") != "1" {
		return def
	}
	n, err := strconv.Atoi(os.Getenv(name))
	if err != nil || n <= 0 {
		return def
	}
	return time.Duration(n) * time.Millisecond
}

// On says whether test mode (FOXSYNC_TEST=1, set only by the e2e scripts) is active.
func On() bool { return os.Getenv("FOXSYNC_TEST") == "1" }

// Bytes is Millis for a size limit in bytes.
func Bytes(name string, def int64) int64 {
	if os.Getenv("FOXSYNC_TEST") != "1" {
		return def
	}
	n, err := strconv.ParseInt(os.Getenv(name), 10, 64)
	if err != nil || n <= 0 {
		return def
	}
	return n
}
