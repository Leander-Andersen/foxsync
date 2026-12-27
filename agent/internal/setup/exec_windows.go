//go:build windows

package setup

import (
	"errors"

	"golang.org/x/sys/windows"
)

// blockedByPolicy: AppLocker and software restriction policies refuse with these.
func blockedByPolicy(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DISABLED_BY_POLICY) || errors.Is(err, windows.ERROR_ACCESS_DISABLED_NO_SAFER_UI_BY_POLICY)
}
