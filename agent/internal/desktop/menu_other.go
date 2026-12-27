//go:build !windows

package desktop

import (
	"os"
	"path/filepath"

	"foxsync/internal/fsutil"
	"foxsync/internal/paths"
	"foxsync/internal/platform"
)

// What the .deb installs (packaging/deb, agent/scripts/installers.sh).
const (
	systemEntry   = "/usr/share/applications/foxsync.desktop"
	systemStarter = "/usr/lib/foxsync/foxsync"
)

func systemStarterEntry() bool {
	for _, p := range []string{systemEntry, systemStarter} {
		if _, err := os.Stat(p); err != nil {
			return false
		}
	}
	return platform.Starter(systemStarter)
}

func ownMenuPath(env paths.Env) string { return appEntryPath(env) }

// ourMenuEntry: an entry the person changed is theirs and stays (it takes the place of the computer's one anyway).
func ourMenuEntry(path, exe string) bool {
	b, err := os.ReadFile(path)
	return err == nil && string(b) == AppEntryText(exe)
}

func writeMenuEntry(env paths.Env, exe string) error {
	p := appEntryPath(env)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(p, []byte(AppEntryText(exe)), 0o644)
}
