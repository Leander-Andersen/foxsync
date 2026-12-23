//go:build !windows

package fsutil

import "errors"

// errHeldOpen stands for the refusal in the tests; only Windows gives one.
var errHeldOpen = errors.New("held open")

func heldOpen(err error) bool { return errors.Is(err, errHeldOpen) }
