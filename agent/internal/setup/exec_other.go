//go:build !windows

package setup

import (
	"errors"
	"syscall"
)

// blockedByPolicy: a home folder mounted noexec gives "permission denied".
func blockedByPolicy(err error) bool { return errors.Is(err, syscall.EACCES) }
