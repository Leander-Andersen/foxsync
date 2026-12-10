//go:build windows

package engine

import (
	"io"
	"os"

	"golang.org/x/sys/windows"
)

// hideInput turns console echo off on r (when it is a console) and returns the function that restores it.
func hideInput(r io.Reader) func() {
	f, ok := r.(*os.File)
	if !ok {
		return func() {}
	}
	h := windows.Handle(f.Fd())
	var old uint32
	if windows.GetConsoleMode(h, &old) != nil {
		return func() {}
	}
	if windows.SetConsoleMode(h, old&^windows.ENABLE_ECHO_INPUT) != nil {
		return func() {}
	}
	return func() { _ = windows.SetConsoleMode(h, old) }
}
