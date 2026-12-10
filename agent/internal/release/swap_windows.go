//go:build windows

package release

func swapIn(tmpName, exe string, beforeSwap func()) (string, error) {
	return swapByRename(tmpName, exe, beforeSwap)
}

func restorePrev(prev, exe string) error { return restoreByRename(prev, exe) }
