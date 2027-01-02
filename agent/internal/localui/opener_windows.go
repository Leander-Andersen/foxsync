//go:build windows

package localui

import "golang.org/x/sys/windows"

// hasDisplay: a logged-in Windows session always has a desktop.
func hasDisplay() bool { return true }

// openURL asks the shell to open target in the person's default browser, as a click on a link does: no program of ours
// or of Windows is started for it.
func openURL(target string) error {
	verb, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, verb, to, nil, nil, windows.SW_SHOWNORMAL)
}
