//go:build !linux && !windows

package hwid

import "errors"

func scan() (Computer, error) {
	return Computer{}, errors.New("reading the hardware works on Windows and Linux only")
}
