package platform

import (
	"errors"
	"os"
	"os/exec"
)

// HandOver runs own with the same arguments and waits for it. ran is false when it could not be started.
func HandOver(own string, args []string) (code int, ran bool, err error) {
	cmd := exec.Command(own, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = append(os.Environ(), handedOver+"=1")
	if err := cmd.Start(); err != nil {
		return 1, false, err
	}
	err = cmd.Wait()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode(), true, nil
	}
	return 0, true, err
}
