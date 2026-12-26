package platform

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// A Windows program is either a console program (a terminal window opens when it is started from Task Scheduler, the
// Run key or a shortcut) or a GUI program (no window, but no output in a terminal either). foxsync needs both: the CLI
// must print, the background programs must not show a window. So the release carries two files built from the same
// source, both listed in the signed manifest: foxsync.exe (console) and foxsyncw.exe (linked with -H windowsgui). Only
// the logon task, the tray's Run key and the Start Menu shortcut use foxsyncw.exe.

// GUIName is the file name of the window-less program on disk.
const GUIName = "foxsyncw.exe"

// ConsoleExeFor maps the path of the window-less program to the console program next to it (any other path is
// returned unchanged). The updater replaces both files, starting from the console one's directory.
func ConsoleExeFor(exe string) string {
	if strings.EqualFold(filepath.Base(exe), GUIName) {
		return filepath.Join(filepath.Dir(exe), "foxsync.exe")
	}
	return exe
}

// GUIPath is where the window-less program of the console program exe lives.
func GUIPath(exe string) string {
	return filepath.Join(filepath.Dir(ConsoleExeFor(exe)), GUIName)
}

// BackgroundExe is the program the logon task, the tray's Run key and the shortcut start: foxsyncw.exe next to exe on
// Windows when it exists, exe itself everywhere else (and on Windows for a hand-copied foxsync.exe without its pair).
func BackgroundExe(exe string) string {
	if runtime.GOOS != "windows" {
		return exe
	}
	if g := GUIPath(exe); fileExists(g) {
		return g
	}
	return exe
}

func fileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}
