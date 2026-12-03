package tray

import (
	"os"
	"syscall"
)

func init() {
	RestartSelf = func(exe string) {
		if exe == "" {
			return
		}
		_ = syscall.Exec(exe, os.Args, os.Environ())
	}
}
