//go:build !windows

package platform

import "errors"

// ListenerPIDs is only implemented on Windows (Linux reads /proc/net/tcp in localui).
func ListenerPIDs(int) ([]int, error) { return nil, errors.New("not supported on this system") }

// ProcessUserSID is only implemented on Windows.
func ProcessUserSID(int) string { return "" }
