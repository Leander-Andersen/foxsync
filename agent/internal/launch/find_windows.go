//go:build windows

package launch

import (
	"os"
	"strings"

	"golang.org/x/sys/windows/registry"

	"foxsync/internal/discover"
)

// findPlatform locates the browser on Windows: first the "App Paths" registration the installers write
// (HKCU, then HKLM, 64 and 32 bit views), then the installers' usual folders.
func findPlatform(family string) string {
	if _, chromium := windowsChromiumDirs[family]; chromium && !discover.ChromiumOnWindows {
		return ""
	}
	for _, exe := range windowsExeNames[family] {
		if noAppPaths[family] {
			break
		}
		for _, root := range []registry.Key{registry.CURRENT_USER, registry.LOCAL_MACHINE} {
			for _, view := range []uint32{registry.WOW64_64KEY, registry.WOW64_32KEY} {
				k, err := registry.OpenKey(root, `SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths\`+exe, registry.QUERY_VALUE|view)
				if err != nil {
					continue
				}
				v, _, err := k.GetStringValue("")
				k.Close()
				v = strings.Trim(strings.TrimSpace(v), `"`)
				if err == nil && v != "" {
					if fi, err := os.Stat(v); err == nil && fi.Mode().IsRegular() {
						return v
					}
				}
			}
		}
	}
	return firstExisting(windowsInstallDirs(family, os.Getenv), windowsExeNames[family])
}
