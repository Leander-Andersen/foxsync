//go:build !windows

package engine

import (
	"io"
	"os"

	"golang.org/x/sys/unix"
)

// hideInput turns terminal echo off on r (when it is a terminal) and returns the function that restores it.
func hideInput(r io.Reader) func() {
	f, ok := r.(*os.File)
	if !ok {
		return func() {}
	}
	fd := int(f.Fd())
	old, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return func() {}
	}
	nt := *old
	nt.Lflag &^= unix.ECHO
	if unix.IoctlSetTermios(fd, unix.TCSETS, &nt) != nil {
		return func() {}
	}
	return func() { _ = unix.IoctlSetTermios(fd, unix.TCSETS, old) }
}
