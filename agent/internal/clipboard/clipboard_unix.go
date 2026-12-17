//go:build !windows

package clipboard

import (
	"errors"
	"os"
	"os/exec"
)

// Copy puts text on the clipboard of the current graphical session.
func Copy(text string) error {
	cands := linuxCommands(os.Getenv, func(n string) bool { _, err := exec.LookPath(n); return err == nil })
	if len(cands) == 0 {
		return ErrUnavailable
	}
	var last error
	for _, c := range cands {
		err := run(c, text)
		if err == nil {
			return nil
		}
		last = err
	}
	return errors.Join(ErrUnavailable, last)
}
