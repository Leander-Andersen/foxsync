package tray

import (
	"foxsync/internal/platform"
	"os"
)

func init() {
	RestartSelf = func(exe string) {
		if exe == "" {
			return
		}
		_ = platform.ReExec(platform.RelaunchPath(exe), os.Args, os.Environ())
	}
}
