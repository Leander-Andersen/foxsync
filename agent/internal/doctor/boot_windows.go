package doctor

import (
	"time"

	"golang.org/x/sys/windows"
)

// bootTime is when the computer was started (the zero time: unknown).
func bootTime() time.Time { return time.Now().Add(-windows.DurationSinceBoot()) }
