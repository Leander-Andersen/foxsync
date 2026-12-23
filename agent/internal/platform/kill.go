package platform

import (
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

var renamedCopy = regexp.MustCompile(`(\.prev|\.old-[0-9a-f]+)$`)

// sameProgram: image is the program exe. An update renames the running program (foxsync.exe.prev, .old-<n>), and on
// Windows exe stands for both foxsync.exe and foxsyncw.exe in its folder.
func sameProgram(image, exe string) bool {
	norm := func(p string) string {
		p = renamedCopy.ReplaceAllString(filepath.Clean(p), "")
		if runtime.GOOS == "windows" {
			p = strings.ToLower(ConsoleExeFor(p))
		}
		return p
	}
	return norm(image) == norm(exe)
}
