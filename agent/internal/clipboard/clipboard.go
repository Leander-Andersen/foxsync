// Package clipboard puts a text on the system clipboard (the tray's "Copy link to foxsync" and `foxsync gui --copy`).
package clipboard

import (
	"errors"
	"os/exec"
	"strings"
	"time"
)

// ErrUnavailable: no way to reach a clipboard was found (no display, or none of wl-copy, xclip, xsel installed).
var ErrUnavailable = errors.New("no clipboard tool found (install wl-clipboard, xclip or xsel)")

// command is one clipboard program that reads the text on stdin.
type command struct {
	Name string
	Args []string
}

// linuxCommands lists the clipboard programs to try, in order: wl-copy when a Wayland session is set, then xclip,
// then xsel (the last two only with an X display). have says whether a program is installed.
func linuxCommands(getenv func(string) string, have func(string) bool) []command {
	var out []command
	if getenv("WAYLAND_DISPLAY") != "" && have("wl-copy") {
		out = append(out, command{"wl-copy", nil})
	}
	if getenv("DISPLAY") != "" {
		if have("xclip") {
			out = append(out, command{"xclip", []string{"-selection", "clipboard"}})
		}
		if have("xsel") {
			out = append(out, command{"xsel", []string{"--clipboard", "--input"}})
		}
	}
	return out
}

// run starts c with text on stdin. wl-copy, xclip and xsel fork a background process that owns the selection, so
// the started process is never killed; it is only reaped when it exits by itself. A failure shows up at once.
func run(c command, text string) error {
	cmd := exec.Command(c.Name, c.Args...)
	cmd.Stdin = strings.NewReader(text)
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-time.After(1500 * time.Millisecond):
		return nil // still serving the selection
	}
}
