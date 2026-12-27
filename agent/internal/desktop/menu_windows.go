//go:build windows

package desktop

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"

	"foxsync/internal/paths"
	"foxsync/internal/platform"
)

// systemStarterEntry: the Start menu shortcut of the MSI for all users, and the program it starts.
func systemStarterEntry() bool {
	if !runKeyAllowed() {
		return false
	}
	menu, err := windows.KnownFolderPath(windows.FOLDERID_CommonPrograms, 0)
	if err != nil {
		return false
	}
	files, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return false
	}
	program := filepath.Join(files, "foxsync", platform.GUIName)
	for _, p := range []string{filepath.Join(menu, "foxsync.lnk"), program} {
		if _, err := os.Stat(p); err != nil {
			return false
		}
	}
	return platform.Starter(program)
}

// ownMenuPath is this person's shortcut ("" under FOXSYNC_HOME, where nothing of the real account is touched).
func ownMenuPath(paths.Env) string {
	if !runKeyAllowed() {
		return ""
	}
	programs, err := windows.KnownFolderPath(windows.FOLDERID_Programs, 0)
	if err != nil {
		return ""
	}
	return filepath.Join(programs, "foxsync.lnk")
}

func ourMenuEntry(string, string) bool { return true }

func writeMenuEntry(env paths.Env, exe string) error {
	return writeShortcut(ownMenuPath(env), platform.BackgroundExe(exe), "gui", filepath.Dir(exe))
}
