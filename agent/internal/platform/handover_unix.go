//go:build !windows

package platform

import (
	"os"
	"syscall"
)

// HandOver replaces this process with own and the same arguments, so that signals and the exit status are its own. It
// only returns when own could not be started (ran false).
func HandOver(own string, args []string) (code int, ran bool, err error) {
	err = syscall.Exec(own, append([]string{own}, args...), append(os.Environ(), handedOver+"=1"))
	return 1, false, err
}
