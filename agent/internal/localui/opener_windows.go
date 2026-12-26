//go:build windows

package localui

import (
	"os/exec"
	"syscall"
)

// hasDisplay: a logged-in Windows session always has a desktop.
func hasDisplay() bool { return true }

// OpenCommand is the command that opens target in the user's default browser. rundll32 hands the address to the
// shell without going through cmd.exe, so characters like & in it need no quoting.
func OpenCommand(target string) (*exec.Cmd, error) {
	c := exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", target)
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return c, nil
}
