//go:build !windows

package doctor

import "errors"

// listFoxsync is only needed on Windows.
func listFoxsync() ([]Proc, error) { return nil, errors.New("not on this system") }
