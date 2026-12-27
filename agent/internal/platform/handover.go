package platform

import (
	"os"
	"path/filepath"
	"runtime"
)

// A foxsync installed for the whole computer (the MSI, the .deb) is only a starter (DESIGN section 102.1): the foxsync
// that works for a person lives in that person's own folder. The file SystemMarker beside the program says so.

// SystemMarker is the file that marks the folder of a starter.
const SystemMarker = "foxsync.system"

// handedOver is set for the program a starter runs, so that it can never go round in circles.
const handedOver = HandedOverEnv

// HandedOverEnv is the name of that variable: the program that was handed to takes it out of its environment, so that
// nothing it starts inherits it.
const HandedOverEnv = "FOXSYNC_HANDOVER"

// resolve follows links (/usr/bin/foxsync leads to /usr/lib/foxsync/foxsync).
func resolve(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

// Starter reports whether exe is a starter.
func Starter(exe string) bool {
	return exe != "" && fileExists(filepath.Join(filepath.Dir(resolve(exe)), SystemMarker))
}

// Own is the program in the person's folder dir that the starter exe hands over to, or "" when it must not: exe is no
// starter, there is no copy, the copy belongs to somebody else or is a starter itself, this process runs as root, or a
// starter ran it.
func Own(exe, dir string) string {
	if !Starter(exe) || os.Getenv(handedOver) != "" || runtime.GOOS != "windows" && Elevated() {
		return ""
	}
	own := filepath.Join(dir, "foxsync")
	if runtime.GOOS == "windows" {
		own += ".exe"
		if filepath.Base(exe) == GUIName {
			own = filepath.Join(dir, GUIName)
		}
	}
	fi, err := os.Stat(own)
	if err != nil || !fi.Mode().IsRegular() || !OwnedByMe(fi) || Starter(own) {
		return ""
	}
	if self, err := os.Stat(exe); err == nil && os.SameFile(self, fi) {
		return ""
	}
	return own
}
