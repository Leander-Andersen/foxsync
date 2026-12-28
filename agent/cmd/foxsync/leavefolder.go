package main

import (
	"os"
	"path/filepath"

	"foxsync/internal/platform"
)

// leaveOwnFolder moves a computer-wide starter out of its own folder. Windows cannot remove a folder that is a running
// program's current folder, and the Start menu entry starts the starter there: an uninstall while its window is open (or
// while a foxsync it handed over to, which inherits the folder, runs on) would leave an empty Program Files\foxsync.
// Only from that very folder: elsewhere the current folder is what relative paths on the command line mean.
func leaveOwnFolder(exe, goos string) {
	if goos != "windows" || !platform.Starter(exe) {
		return
	}
	wd, err := os.Stat(".")
	if err != nil {
		return
	}
	if own, err := os.Stat(filepath.Dir(exe)); err != nil || !os.SameFile(wd, own) {
		return
	}
	if home, err := os.UserHomeDir(); err == nil {
		_ = os.Chdir(home)
	}
}
