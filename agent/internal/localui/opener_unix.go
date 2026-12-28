//go:build !windows

package localui

import (
	"os"
	"os/exec"
)

func hasDisplay() bool {
	return os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != ""
}

// openURL opens target in the person's default browser (xdg-open), detached.
func openURL(target string) error {
	p, err := exec.LookPath("xdg-open")
	if err != nil {
		return err
	}
	c := exec.Command(p, target)
	if err := c.Start(); err != nil {
		return err
	}
	go func() { _ = c.Wait() }()
	return nil
}
