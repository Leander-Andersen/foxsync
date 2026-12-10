//go:build !windows

package localui

import "foxsync/internal/state"

// oursWindows exists only to keep ours() free of build tags.
func oursWindows(*state.UISession) bool { return false }
