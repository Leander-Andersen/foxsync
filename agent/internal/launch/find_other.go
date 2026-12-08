//go:build !windows

package launch

// findPlatform has nothing to add on Linux: the PATH, snap and Flatpak lookups in Find cover it.
func findPlatform(string) string { return "" }
