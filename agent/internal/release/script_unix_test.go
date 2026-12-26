//go:build !windows

package release

import (
	"os"
	"testing"
)

// script is a fake foxsync program that answers `version` with v.
func script(_ testing.TB, v string) []byte {
	return []byte("#!/bin/sh\necho foxsync " + v + " \\(commit x\\)\n")
}

// noVersionProg is a fake program that cannot tell its version.
func noVersionProg(_ testing.TB) []byte { return []byte("#!/bin/sh\nexit 1\n") }

// writeProg writes a fake program that answers `version` with v ("" = it cannot tell).
func writeProg(t testing.TB, path, v string) error {
	if v == "" {
		return os.WriteFile(path, noVersionProg(t), 0o755)
	}
	return os.WriteFile(path, script(t, v), 0o755)
}
