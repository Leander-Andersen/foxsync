//go:build !windows

package notify

// Settle is for Windows, where a notification goes away with the process that shows it. Here the desktop keeps it.
func Settle() {}
