//go:build !windows

package release

import "os"

func swapIn(tmpName, exe string, beforeSwap func()) (string, error) {
	return swapByLink(tmpName, exe, beforeSwap)
}

func restorePrev(prev, exe string) error { return os.Rename(prev, exe) }
