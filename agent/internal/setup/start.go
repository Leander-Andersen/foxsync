package setup

import "strings"

// Mode is what a start without arguments does.
type Mode int

const (
	ShowHelp   Mode = iota // a terminal program: the list of commands
	ShowWindow             // the setup window
	OpenPage               // the installed foxsync: its page
)

// StartMode decides what a start without arguments does on Windows (DESIGN section 102.2). name is the program's file
// name, window whether it is the window-less program, installed whether foxsync.exe is beside it (an installed place)
// and starter whether it is the computer-wide one.
func StartMode(name string, window, installed, starter bool) Mode {
	switch {
	case starter, strings.HasPrefix(strings.ToLower(name), NamePrefix):
		return ShowWindow
	case window && !installed:
		return ShowWindow
	case window:
		return OpenPage
	}
	return ShowHelp
}
