//go:build !windows

package localui

import (
	"os"
	"os/exec"
)

func hasDisplay() bool {
	return os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != ""
}

// OpenCommand is the command that opens target in the user's default browser (xdg-open).
func OpenCommand(target string) (*exec.Cmd, error) {
	p, err := exec.LookPath("xdg-open")
	if err != nil {
		return nil, err
	}
	return exec.Command(p, target), nil
}
