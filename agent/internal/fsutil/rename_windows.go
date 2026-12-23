package fsutil

import (
	"errors"

	"golang.org/x/sys/windows"
)

// heldOpen says whether err is what Windows answers while another program has the file open.
func heldOpen(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}
